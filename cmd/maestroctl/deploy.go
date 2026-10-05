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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/peterbourgon/ff/v3/ffcli"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleapi"
)

func newDeployCommand(stdout, stderr io.Writer, client *http.Client) *ffcli.Command {
	flags := newFlagSet("maestroctl scripts deploy", stderr)
	root, pattern := repositoryFlags(flags)
	results := flags.String("results", "", "directory for each tenant's plan.json and deploy.json")
	tunnels := tunnelFlag{}
	flags.Var(tunnels, "tunnel", "local Teleport application tunnel as APP=ADDRESS; repeat for each app")
	return &ffcli.Command{
		Name:       "deploy",
		ShortUsage: "maestroctl scripts deploy [-repository DIR] -deployments GLOB [-results DIR] [-tunnel APP=ADDRESS ...]",
		ShortHelp:  "Plan and atomically deploy each tenant's script bundle.",
		LongHelp: `EXAMPLES
  maestroctl scripts deploy -repository .prepared-bundles -deployments deployments/site/deployment.yaml \
    -tunnel maestro-site=127.0.0.1:8080 -results results`,
		FlagSet: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return errors.New("scripts deploy accepts no arguments")
			}
			deployments, err := findDeployments(*root, *pattern)
			if err != nil {
				return err
			}
			connections, err := deploymentConnections(ctx, client, deployments, tunnels)
			if err != nil {
				return err
			}
			return runTenants(stdout, stderr, deployments, "deploy", func(tenant tenant, output io.Writer) error {
				connection, err := connections[tenant.deployment.name]()
				if err != nil {
					return err
				}
				return deployTenant(ctx, output, client, connection, *root, *results, tenant)
			})
		},
	}
}

// deployTenant plans the tenant's bundle and deploys the planned body at the
// planned generation.
func deployTenant(
	ctx context.Context,
	output io.Writer,
	client *http.Client,
	connection bundleConnection,
	root string,
	results string,
	tenant tenant,
) error {
	body, plan, err := planTenant(ctx, output, client, connection, root, results, tenant)
	if err != nil {
		return err
	}
	deployURL, err := bundleEndpoint(connection.server, tenant.id)
	if err != nil {
		return err
	}
	headers := http.Header{"If-Match": []string{scriptbundleapi.GenerationETag(plan.BaseGeneration)}}
	deployment, err := requestBundleJSON[scriptbundleapi.DeploymentResponse](ctx, client, bundleAPIRequest{
		operation: "deploy",
		method:    http.MethodPut,
		endpoint:  deployURL,
		auth:      connection.auth,
		body:      body,
		headers:   headers,
	})
	if err != nil {
		return err
	}
	if err = tenant.writeResult(results, "deploy.json", deployment); err != nil {
		return err
	}
	return writeHumanDeployment(output, deployment)
}

func writeHumanDeployment(w io.Writer, deployment scriptbundleapi.DeploymentResponse) error {
	_, err := fmt.Fprintf(
		w,
		"Bundle %s for tenant %s at generation %d\n",
		deployment.Outcome,
		deployment.TenantID,
		deployment.Generation,
	)
	return err
}

func decodeBundleCommandError(operation, status string, body []byte) error {
	var envelope struct {
		Error scriptbundleapi.APIError `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Error.Message != "" {
		return fmt.Errorf("bundle %s failed (%s): %s", operation, envelope.Error.Code, envelope.Error.Message)
	}
	return fmt.Errorf("bundle %s failed: Maestro returned %s", operation, status)
}

func writeIndentedJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("write bundle result: %w", err)
	}
	return nil
}
