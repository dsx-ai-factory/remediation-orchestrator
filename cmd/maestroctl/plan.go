// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/peterbourgon/ff/v3/ffcli"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/version"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleapi"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
)

const (
	maxBundleResponseBytes = 4 << 20
	bundleRequestTimeout   = 1 * time.Minute
	nvproxyAuthTokenHeader = "X-Nvproxy-Auth-Token"
)

var errBundlePlanRedirect = errors.New("bundle API redirects are not supported")

func newBundleHTTPClient() *http.Client {
	return &http.Client{
		Timeout: bundleRequestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errBundlePlanRedirect
		},
	}
}

type bundleRequestAuth struct {
	bearerToken  string
	nvproxyToken string
}

func bundleRequestAuthFromEnvironment() bundleRequestAuth {
	return bundleRequestAuth{
		bearerToken:  os.Getenv("MAESTRO_TOKEN"),
		nvproxyToken: os.Getenv("MAESTRO_NVPROXY_TOKEN"),
	}
}

func (auth bundleRequestAuth) setRequestHeader(request *http.Request) error {
	bearerToken := strings.TrimSpace(auth.bearerToken)
	nvproxyToken := strings.TrimSpace(auth.nvproxyToken)
	if bearerToken != "" && nvproxyToken != "" {
		return errors.New("MAESTRO_TOKEN and MAESTRO_NVPROXY_TOKEN cannot both be set")
	}
	if bearerToken != "" {
		request.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	if nvproxyToken != "" {
		request.Header.Set(nvproxyAuthTokenHeader, nvproxyToken)
	}
	return nil
}

// tunnelFlag collects repeated -tunnel APP=ADDRESS values.
type tunnelFlag map[string]string

func (tunnels tunnelFlag) String() string {
	return ""
}

func (tunnels tunnelFlag) Set(value string) error {
	app, address, ok := strings.Cut(value, "=")
	if !ok || app == "" || address == "" {
		return errors.New("tunnel must be APP=ADDRESS")
	}
	if _, exists := tunnels[app]; exists {
		return fmt.Errorf("duplicate tunnel for Teleport app %q", app)
	}
	tunnels[app] = address
	return nil
}

// bundleConnection is how requests reach one deployment's Remediation Orchestrator server.
type bundleConnection struct {
	server string
	auth   bundleRequestAuth
}

// deploymentConnections opens each deployment's connection once, when its
// first tenant needs it. Without client credentials, a personal MAESTRO_TOKEN
// stands in, but only for a single bearer or nvproxy deployment, because a
// token fits one server's API scope.
func deploymentConnections(
	ctx context.Context,
	client *http.Client,
	deployments []deployment,
	tunnels tunnelFlag,
) (map[string]func() (bundleConnection, error), error) {
	grant := &clientcredentials.Config{
		ClientID:     os.Getenv("MAESTRO_SCRIPT_MANAGER_CLIENT_ID"),
		ClientSecret: os.Getenv("MAESTRO_SCRIPT_MANAGER_CLIENT_SECRET"),
		TokenURL:     os.Getenv("MAESTRO_TOKEN_URL"),
		AuthStyle:    oauth2.AuthStyleInParams,
	}
	personalToken := ""
	if grant.ClientID == "" || grant.ClientSecret == "" || grant.TokenURL == "" {
		grant = nil
		personalToken = strings.TrimSpace(os.Getenv("MAESTRO_TOKEN"))
		remote := 0
		for _, deployment := range deployments {
			if deployment.config.Authentication != "teleport" {
				remote++
			}
		}
		if personalToken != "" && remote > 1 {
			return nil, fmt.Errorf("MAESTRO_TOKEN fits one deployment; -deployments matched %d bearer or nvproxy deployments", remote)
		}
	}
	connections := make(map[string]func() (bundleConnection, error), len(deployments))
	for _, deployment := range deployments {
		connections[deployment.name] = sync.OnceValues(func() (bundleConnection, error) {
			return connect(ctx, client, deployment.config, tunnels, grant, personalToken)
		})
	}
	return connections, nil
}

// connect reaches Teleport deployments through their local tunnel, which
// carries the identity, and the others with a client-credentials token for
// the deployment's API scope, or the personal token when grant is nil.
func connect(
	ctx context.Context,
	client *http.Client,
	config deploymentConfig,
	tunnels tunnelFlag,
	grant *clientcredentials.Config,
	personalToken string,
) (bundleConnection, error) {
	if config.Authentication == "teleport" {
		address, ok := tunnels[config.TeleportApp]
		if !ok {
			return bundleConnection{}, fmt.Errorf("no -tunnel for Teleport app %q", config.TeleportApp)
		}
		return bundleConnection{server: "http://" + address}, nil
	}
	accessToken := personalToken
	if grant != nil {
		scoped := *grant
		scoped.Scopes = []string{config.MaestroAPIScope}
		token, err := scoped.Token(context.WithValue(ctx, oauth2.HTTPClient, client))
		if err != nil {
			return bundleConnection{}, fmt.Errorf("get Maestro access token: %w", err)
		}
		accessToken = token.AccessToken
	}
	if accessToken == "" {
		return bundleConnection{}, errors.New(
			"MAESTRO_TOKEN_URL, MAESTRO_SCRIPT_MANAGER_CLIENT_ID, and MAESTRO_SCRIPT_MANAGER_CLIENT_SECRET, or MAESTRO_TOKEN for one deployment, are required",
		)
	}
	if config.Authentication == "bearer" {
		return bundleConnection{server: config.MaestroURL, auth: bundleRequestAuth{bearerToken: accessToken}}, nil
	}
	return bundleConnection{server: config.MaestroURL, auth: bundleRequestAuth{nvproxyToken: accessToken}}, nil
}

func newPlanCommand(stdout, stderr io.Writer, client *http.Client) *ffcli.Command {
	flags := newFlagSet("maestroctl scripts plan", stderr)
	root, pattern := repositoryFlags(flags)
	results := flags.String("results", "", "directory for each tenant's plan.json")
	tunnels := tunnelFlag{}
	flags.Var(tunnels, "tunnel", "local Teleport application tunnel as APP=ADDRESS; repeat for each app")
	return &ffcli.Command{
		Name:       "plan",
		ShortUsage: "maestroctl scripts plan [-repository DIR] -deployments GLOB [-results DIR] [-tunnel APP=ADDRESS ...]",
		ShortHelp:  "Compare each tenant's script bundle with its Remediation Orchestrator server without deploying it.",
		LongHelp: `EXAMPLES
  # A deployment that authenticates with a Teleport app tunnel
  maestroctl scripts plan -repository .prepared-bundles -deployments deployments/site/deployment.yaml \
    -tunnel maestro-site=127.0.0.1:8080

  # A deployment that authenticates with a personal token
  MAESTRO_TOKEN="$(cat token)" maestroctl scripts plan -repository .prepared-bundles \
    -deployments deployments/site/deployment.yaml -results results`,
		FlagSet: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return errors.New("scripts plan accepts no arguments")
			}
			deployments, err := findDeployments(*root, *pattern)
			if err != nil {
				return err
			}
			connections, err := deploymentConnections(ctx, client, deployments, tunnels)
			if err != nil {
				return err
			}
			return runTenants(stdout, stderr, deployments, "plan", func(tenant tenant, output io.Writer) error {
				connection, err := connections[tenant.deployment.name]()
				if err != nil {
					return err
				}
				_, _, err = planTenant(ctx, output, client, connection, *root, *results, tenant)
				return err
			})
		},
	}
}

// planTenant requests a server-side plan for the tenant's bundle, reports it,
// and returns the planned request body with the plan.
func planTenant(
	ctx context.Context,
	output io.Writer,
	client *http.Client,
	connection bundleConnection,
	root string,
	results string,
	tenant tenant,
) ([]byte, scriptbundleplan.Plan, error) {
	var plan scriptbundleplan.Plan
	body, err := loadBundleBody(ctx, root, tenant.manifest)
	if err != nil {
		return nil, plan, err
	}
	endpoint, err := planEndpoint(connection.server, tenant.id)
	if err != nil {
		return nil, plan, err
	}
	plan, err = requestBundlePlan(ctx, client, endpoint, connection.auth, body)
	if err != nil {
		return nil, plan, err
	}
	if err = tenant.writeResult(results, "plan.json", plan); err != nil {
		return nil, plan, err
	}
	if err = writeHumanPlan(output, plan); err != nil {
		return nil, plan, err
	}
	if !plan.Valid {
		return nil, plan, errors.New("bundle is not valid for the tenant runtime")
	}
	return body, plan, nil
}

func loadBundleBody(ctx context.Context, root, manifest string) ([]byte, error) {
	bundle, err := scriptbundle.LoadFromManifest(ctx, root, filepath.Join(root, filepath.FromSlash(manifest)))
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(bundle.Payload)
	if err != nil {
		return nil, fmt.Errorf("encode script bundle: %w", err)
	}
	return body, nil
}

func requestBundlePlan(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	auth bundleRequestAuth,
	body []byte,
) (scriptbundleplan.Plan, error) {
	return requestBundleJSON[scriptbundleplan.Plan](ctx, client, bundleAPIRequest{
		operation: "plan",
		method:    http.MethodPost,
		endpoint:  endpoint,
		auth:      auth,
		body:      body,
	})
}

type bundleAPIRequest struct {
	operation string
	method    string
	endpoint  string
	auth      bundleRequestAuth
	body      []byte
	headers   http.Header
}

func requestBundleJSON[T any](
	ctx context.Context,
	client *http.Client,
	input bundleAPIRequest,
) (T, error) {
	var zero T
	var body io.Reader
	if input.body != nil {
		body = bytes.NewReader(input.body)
	}
	request, err := http.NewRequestWithContext(ctx, input.method, input.endpoint, body)
	if err != nil {
		return zero, fmt.Errorf("create bundle %s request: %w", input.operation, err)
	}
	request.Header.Set("User-Agent", "maestroctl/"+version.Version)
	for name, values := range input.headers {
		request.Header[name] = append([]string(nil), values...)
	}
	if input.body != nil {
		request.Header.Set("Content-Type", scriptbundleapi.MediaType)
	}
	if err = input.auth.setRequestHeader(request); err != nil {
		return zero, err
	}

	response, err := client.Do(request)
	if err != nil {
		return zero, fmt.Errorf("request bundle %s: %w", input.operation, err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxBundleResponseBytes+1))
	if err != nil {
		return zero, fmt.Errorf("read bundle %s response: %w", input.operation, err)
	}
	if len(responseBody) > maxBundleResponseBytes {
		return zero, fmt.Errorf("bundle %s response exceeds the supported size", input.operation)
	}
	if response.StatusCode != http.StatusOK {
		return zero, decodeBundleCommandError(input.operation, response.Status, responseBody)
	}

	var result T
	if err = json.Unmarshal(responseBody, &result); err != nil {
		return zero, fmt.Errorf("decode bundle %s response: %w", input.operation, err)
	}
	return result, nil
}

// planEndpoint validates a Remediation Orchestrator server URL and builds its tenant plan URL.
func planEndpoint(server, tenantID string) (string, error) {
	return bundleEndpoint(server, tenantID, "plan")
}

func bundleEndpoint(server, tenantID string, suffix ...string) (string, error) {
	if server == "" {
		return "", errors.New("Maestro server URL is required; use -server or MAESTROCTL_SERVER")
	}
	if tenantID == "" {
		return "", errors.New("tenant ID is required; use -tenant or MAESTROCTL_TENANT")
	}
	base, err := url.Parse(server)
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") {
		return "", errors.New("Maestro server must be an absolute HTTP or HTTPS URL")
	}
	if base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", errors.New("Maestro server URL must not contain credentials, a query, or a fragment")
	}
	if base.Scheme == "http" && !isLoopbackHost(base.Hostname()) {
		return "", errors.New("Maestro server must use HTTPS unless it is on loopback")
	}
	parts := []string{"api", "v1", "tenant", url.PathEscape(tenantID), "bundle"}
	parts = append(parts, suffix...)
	return base.JoinPath(parts...).String(), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// writeHumanPlan writes a plan as concise text for interactive CLI use.
func writeHumanPlan(w io.Writer, plan scriptbundleplan.Plan) error {
	if _, err := fmt.Fprintf(w, "Plan for tenant %s at generation %d\n", plan.TenantID, plan.BaseGeneration); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(
		w,
		"Release identity: bundle %s, runtime %s\n",
		plan.ReleaseIdentity.BundleDigest,
		plan.ReleaseIdentity.ScriptRuntimeDigest,
	); err != nil {
		return err
	}
	for _, group := range []struct {
		name  string
		items []string
	}{
		{name: "Create", items: plan.Create},
		{name: "Update", items: plan.Update},
		{name: "Remove", items: plan.Remove},
		{name: "Unchanged", items: plan.Unchanged},
	} {
		value := "none"
		if len(group.items) > 0 {
			value = strings.Join(group.items, ", ")
		}
		if _, err := fmt.Fprintf(w, "%s (%d): %s\n", group.name, len(group.items), value); err != nil {
			return err
		}
	}
	for _, diagnostic := range plan.Diagnostics {
		if _, err := fmt.Fprintf(w, "Diagnostic: %s\n", diagnostic.Message); err != nil {
			return err
		}
	}
	return nil
}
