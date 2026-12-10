// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/vaultssh"
)

// ModuleConfig configures NICo data-hall connections and bindings.
type ModuleConfig struct {
	// EnableDPURemediation permits DPU-changing operations after their target
	// and attached-instance checks pass. It defaults to false.
	EnableDPURemediation bool `toml:"enable_dpu_remediation"`

	// Org is the path segment in /v2/org/<org>/nico/...
	Org string `toml:"org"`

	// SSATokenURL is the OAuth2 client-credentials token endpoint.
	SSATokenURL string `toml:"ssa_token_url"`

	// ClientID and ClientSecret are the SSA client credentials. ClientSecret
	// is env-substituted at load, so it freezes at process start.
	ClientID     string `toml:"client_id"`
	ClientSecret string `toml:"client_secret"`

	// ClientSecretPath points at a file holding the SSA client secret. The
	// file is re-read on every mint, so a rotated credential is picked up
	// without a restart. Set exactly one of client_secret and
	// client_secret_path.
	ClientSecretPath string `toml:"client_secret_path"`

	// Scope defaults to "carbide" when empty.
	Scope string `toml:"scope"`

	// RequestTimeout for HTTP and generated gRPC calls, defaults to 30s when empty.
	RequestTimeout string `toml:"request_timeout"`

	// Shared direct admin gRPC TLS fields apply to data halls without
	// AgentGRPCAddr, unless overridden at the per-data-hall level.
	AdminGRPCAuthority  string `toml:"admin_grpc_authority"`
	AdminClientCertPath string `toml:"admin_client_cert_path"`
	AdminClientKeyPath  string `toml:"admin_client_key_path"`
	AdminRootCAPath     string `toml:"admin_root_ca_path"`

	// Agent TLS fields authenticate Remediation Orchestrator to data-hall Agents. They are shared
	// because the same Remediation Orchestrator identity is presented to every Agent.
	AgentClientCertPath string `toml:"agent_client_cert_path"`
	AgentClientKeyPath  string `toml:"agent_client_key_path"`
	AgentRootCAPath     string `toml:"agent_root_ca_path"`

	// ScreeningImage describes the operating system definition Remediation Orchestrator
	// registers in every data hall so that screening instances boot trusting
	// the Vault SSH CA. Leaving manifest_url unset disables screening
	// operating system management for this deployment.
	ScreeningImage ScreeningImageConfig `toml:"screening_image"`

	// SSH configures Remediation Orchestrator's Vault-signed SSH access to
	// screening instances. Leaving it unset disables the SSH activities for
	// this deployment, except that a configured screening_image requires it:
	// the reconciler reads the CA public key from its Vault mount.
	SSH *SSHConfig `toml:"ssh"`

	// DataHalls is the list of per-data-hall endpoints.
	DataHalls []DataHallConfig `toml:"data_halls"`
}

// Defaults for [modules.nico.ssh.vault_config]. One Vault serves every
// deployment, so these name the same objects everywhere and only addr and
// auth_mount_path vary. docs/nico-ssh-vault-setup.md is the contract these
// mirror; change them together.
const (
	defaultSSHAuthRole = "maestro-screening-ssh-issuer"
	// defaultSSHTokenPath is where the pod spec projects the Vault-audience
	// service-account token.
	defaultSSHTokenPath = "/var/run/secrets/vault/token"
	defaultSSHMount     = "ssh/maestro-screening"
	defaultSSHRole      = "maestro"

	defaultSSHUsername                     = "maestro"
	defaultSSHExecutionManagementDirectory = "/tmp/maestro-nico-ssh"
	defaultSSHConnectTimeout               = 30 * time.Second
	defaultSSHCommandRetryWait             = 30 * time.Second
)

var sshManagementDirectoryPattern = regexp.MustCompile(`^/[A-Za-z0-9/._-]*$`)

// SSHConfig configures Vault-signed SSH for the nico module.
type SSHConfig struct {
	// VaultConfig describes the Vault SSH signing role. Its mount holds the
	// user CA whose public key screening instances install as
	// TrustedUserCAKeys. Read it through vaultConfig(), which fills defaults.
	VaultConfig vaultssh.Config `toml:"vault_config"`

	// Username is the login and certificate principal. The Vault role issues
	// certificates only for this principal, and the screening image bakes the
	// matching account.
	Username string `toml:"username"`

	// ExecutionManagementDirectory holds one directory per detached command.
	ExecutionManagementDirectory string `toml:"execution_management_directory"`

	// ConnectTimeout bounds the SSH handshake over an opened tunnel.
	ConnectTimeout time.Duration `toml:"connect_timeout"`

	// CommandRetryWait paces the executor's launch and output-extraction
	// retries. Tests shorten it so they do not sleep.
	CommandRetryWait time.Duration `toml:"command_retry_wait"`
}

// The accessors fill defaults; validation and construction both go through
// them so they agree on the effective values.

func (c SSHConfig) username() string {
	if c.Username == "" {
		return defaultSSHUsername
	}
	return c.Username
}

func (c SSHConfig) executionManagementDirectory() string {
	if c.ExecutionManagementDirectory == "" {
		return defaultSSHExecutionManagementDirectory
	}
	return c.ExecutionManagementDirectory
}

func (c SSHConfig) connectTimeout() time.Duration {
	if c.ConnectTimeout == 0 {
		return defaultSSHConnectTimeout
	}
	return c.ConnectTimeout
}

func (c SSHConfig) commandRetryWait() time.Duration {
	if c.CommandRetryWait == 0 {
		return defaultSSHCommandRetryWait
	}
	return c.CommandRetryWait
}

// vaultConfig is VaultConfig with defaults filled in. Validation and the
// signer source both go through it so they agree on the effective values.
func (c SSHConfig) vaultConfig() vaultssh.Config {
	vc := c.VaultConfig
	if vc.AuthRole == "" {
		vc.AuthRole = defaultSSHAuthRole
	}
	if vc.ServiceAccountTokenPath == "" {
		vc.ServiceAccountTokenPath = defaultSSHTokenPath
	}
	if vc.Mount == "" {
		vc.Mount = defaultSSHMount
	}
	if vc.SSHRole == "" {
		vc.SSHRole = defaultSSHRole
	}
	return vc
}

func (c SSHConfig) validate() error {
	if err := c.vaultConfig().Validate(); err != nil {
		return fmt.Errorf("ssh.vault_config: %w", err)
	}
	// vaultssh.Sign rechecks this at the sink; checking the post-default value
	// here turns a certificate-for-two-principals surprise into a boot error.
	if username := c.username(); strings.ContainsAny(username, ", \t\n\r\f\v") {
		return fmt.Errorf("ssh.username %q must not contain commas or whitespace", username)
	}
	// The directory is interpolated into the remote launch script, so confine
	// it to characters that cannot terminate a quoted string or expand, and
	// require an absolute path so it cannot resolve against the login's home.
	if directory := c.executionManagementDirectory(); !sshManagementDirectoryPattern.MatchString(directory) {
		return fmt.Errorf("ssh.execution_management_directory %q must be an absolute path using only letters, digits, '/', '.', '_', and '-'", directory)
	}
	if c.connectTimeout() <= 0 {
		return fmt.Errorf("ssh.connect_timeout must be positive, got %s", c.connectTimeout())
	}
	if c.commandRetryWait() <= 0 {
		return fmt.Errorf("ssh.command_retry_wait must be positive, got %s", c.commandRetryWait())
	}
	return nil
}

// DataHallConfig holds per-data-hall endpoint configuration.
type DataHallConfig struct {
	// Cluster is the human label (e.g. "az51-dev3-dh2").
	Cluster string `toml:"cluster"`

	// RESTBaseURL is the endpoint for this data hall's carbide-rest-api.
	RESTBaseURL string `toml:"rest_base_url"`

	// SiteID supplies the site for this connection's tenant-operations VPC and
	// is a fallback when resolving a machine's network context. It does not
	// select a connection or filter list_machines, which forwards
	// the caller's optional site_id to NICo.
	SiteID string `toml:"site_id"`

	// RESTSiteID is the NICo REST site UUID used to validate preserving DPU
	// repair and recovery. It defaults to SiteID. Agent call-home uses SiteID.
	RESTSiteID string `toml:"rest_site_id"`

	// MaestroVPCID is the authoritative Remediation Orchestrator/Agent VPC for this data hall.
	// Dynamic break-fix peering connects this VPC to the site's deterministic
	// Break-Fix VPC.
	MaestroVPCID string `toml:"maestro_vpc_id"`

	// AgentCallHome routes NICo REST and unary gRPC requests over the Agent's
	// outbound session instead of requiring Agent ingress endpoints.
	AgentCallHome bool `toml:"agent_call_home"`

	// AgentRESTURL and AgentGRPCAddr are the Agent endpoints used when
	// relaying through the Agent. AgentTLSServerName is the SNI name verified by
	// the CSC-side Agent client.
	AgentRESTURL       string `toml:"agent_rest_url"`
	AgentGRPCAddr      string `toml:"agent_grpc_addr"`
	AgentTLSServerName string `toml:"agent_tls_server_name"`

	// AdminGRPCAddr is the direct NICo gRPC endpoint for this data hall.
	// AgentGRPCAddr takes precedence when the data hall uses an Agent.
	AdminGRPCAddr string `toml:"admin_grpc_addr"`

	// Per-data-hall direct admin TLS overrides are optional. When empty, the
	// shared top-level values from ModuleConfig are used instead.
	AdminGRPCAuthority  string `toml:"admin_grpc_authority"`
	AdminClientCertPath string `toml:"admin_client_cert_path"`
	AdminClientKeyPath  string `toml:"admin_client_key_path"`
	AdminRootCAPath     string `toml:"admin_root_ca_path"`
}

// resolvedGRPCConfig holds the chosen direct admin or Agent gRPC connection.
type resolvedGRPCConfig struct {
	GRPCAddr       string
	GRPCAuthority  string
	ClientCertPath string
	ClientKeyPath  string
	RootCAPath     string
}

// resolveGRPCConfig applies Agent routing and shared direct gRPC TLS defaults.
func (c *ModuleConfig) resolveGRPCConfig(dh DataHallConfig) *resolvedGRPCConfig {
	if dh.AgentGRPCAddr != "" {
		return &resolvedGRPCConfig{
			GRPCAddr:       dh.AgentGRPCAddr,
			GRPCAuthority:  dh.AgentTLSServerName,
			ClientCertPath: c.AgentClientCertPath,
			ClientKeyPath:  c.AgentClientKeyPath,
			RootCAPath:     c.AgentRootCAPath,
		}
	}
	return &resolvedGRPCConfig{
		GRPCAddr:       dh.AdminGRPCAddr,
		GRPCAuthority:  firstNonEmpty(dh.AdminGRPCAuthority, c.AdminGRPCAuthority),
		ClientCertPath: firstNonEmpty(dh.AdminClientCertPath, c.AdminClientCertPath),
		ClientKeyPath:  firstNonEmpty(dh.AdminClientKeyPath, c.AdminClientKeyPath),
		RootCAPath:     firstNonEmpty(dh.AdminRootCAPath, c.AdminRootCAPath),
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (c ModuleConfig) Validate() error {
	if c.RequestTimeout != "" {
		if _, err := time.ParseDuration(c.RequestTimeout); err != nil {
			return fmt.Errorf("invalid request_timeout: %w", err)
		}
	}

	if err := c.ScreeningImage.validate(); err != nil {
		return err
	}

	if c.SSH != nil {
		if err := c.SSH.validate(); err != nil {
			return err
		}
	}

	if len(c.DataHalls) == 0 {
		return errors.New("at least one data_halls entry is required")
	}

	// Cluster labels are the connection names callers route by, so they must
	// be unique. Several entries may serve the same site: a site is a NICo
	// request parameter, and one site can be reached over more than one route.
	seenClusters := make(map[string]int, len(c.DataHalls))
	for i, dh := range c.DataHalls {
		if prev, ok := seenClusters[dh.Cluster]; ok {
			return fmt.Errorf("data_halls[%d].cluster %q duplicates data_halls[%d]", i, dh.Cluster, prev)
		}
		seenClusters[dh.Cluster] = i
		if err := c.validateDataHall(i, dh); err != nil {
			return err
		}
	}
	return c.validateScreeningHalls()
}

// validateScreeningHalls refuses a screening image the reconciler could not
// register everywhere: the definition carries the CA public key read from the
// Vault SSH table, it is created over REST, and the site is what lets
// screeningHallClusterNames tell two entries for one hall apart, so a deployment missing
// any of the three would fail on every run instead of at load.
func (c ModuleConfig) validateScreeningHalls() error {
	if !c.ScreeningImage.configured() {
		return nil
	}
	if c.SSH == nil {
		return errors.New("screening_image requires [modules.nico.ssh]; the reconciler reads the SSH CA public key from its Vault mount")
	}
	for i, dh := range c.DataHalls {
		if !dh.restEnabled() {
			return fmt.Errorf("data_halls[%d]: screening_image requires NICo REST", i)
		}
		if dh.SiteID == "" {
			return fmt.Errorf("data_halls[%d].site_id is required when screening_image is configured", i)
		}
	}
	return nil
}

// screeningHallClusterNames picks one cluster name per site. Several data hall entries may
// reach the same site over different routes, and that site's NICo holds the
// definition, so a second entry would only race the first to a conflict.
// Config order decides which entry does the work, and Validate has already
// required a site on every entry.
func (c ModuleConfig) screeningHallClusterNames() []string {
	halls := make([]string, 0, len(c.DataHalls))
	seenSites := make(map[string]bool, len(c.DataHalls))
	for _, dh := range c.DataHalls {
		if seenSites[dh.SiteID] {
			continue
		}
		seenSites[dh.SiteID] = true
		halls = append(halls, dh.Cluster)
	}
	return halls
}

func (c ModuleConfig) validateDataHall(idx int, dh DataHallConfig) error {
	prefix := fmt.Sprintf("data_halls[%d]", idx)
	if dh.Cluster == "" {
		return fmt.Errorf("%s: cluster is required", prefix)
	}
	if dh.RESTSiteID != "" {
		if _, err := uuid.Parse(dh.RESTSiteID); err != nil {
			return fmt.Errorf("%s: invalid rest_site_id: %w", prefix, err)
		}
	}
	if dh.MaestroVPCID != "" {
		if _, err := uuid.Parse(dh.MaestroVPCID); err != nil {
			return fmt.Errorf("%s: invalid maestro_vpc_id: %w", prefix, err)
		}
	}
	if dh.AgentCallHome {
		if dh.SiteID == "" {
			return fmt.Errorf("%s: site_id is required for Agent call-home", prefix)
		}
		if dh.RESTBaseURL != "" || dh.AgentRESTURL != "" || dh.AgentGRPCAddr != "" || dh.AdminGRPCAddr != "" {
			return fmt.Errorf("%s: Agent call-home cannot be combined with direct or Agent ingress endpoints", prefix)
		}
	}
	if !dh.restEnabled() && !dh.grpcEnabled() {
		return fmt.Errorf("%s: at least one NICo REST or gRPC route is required", prefix)
	}
	if err := dh.restValidateConfig(c); err != nil {
		return fmt.Errorf("%s: %w", prefix, err)
	}
	if err := dh.grpcValidateConfig(c); err != nil {
		return fmt.Errorf("%s: %w", prefix, err)
	}
	return nil
}

func (dh DataHallConfig) restEnabled() bool {
	return dh.RESTBaseURL != "" || dh.AgentRESTURL != "" || dh.AgentCallHome
}

func (dh DataHallConfig) grpcEnabled() bool {
	return dh.AdminGRPCAddr != "" || dh.AgentGRPCAddr != "" || dh.AgentCallHome
}

func (dh DataHallConfig) restValidateConfig(c ModuleConfig) error {
	if !dh.restEnabled() || dh.AgentCallHome {
		return nil
	}
	if dh.AgentRESTURL != "" {
		return c.validateAgentConfig(dh)
	}
	// Direct REST uses shared SSA credentials; Agent routes authenticate locally.
	if c.Org == "" {
		return errors.New("org is required")
	}
	if c.SSATokenURL == "" {
		return errors.New("ssa_token_url is required")
	}
	if c.ClientID == "" {
		return errors.New("client_id is required")
	}
	if c.ClientSecret == "" && c.ClientSecretPath == "" {
		return errors.New("client_secret or client_secret_path is required")
	}
	if c.ClientSecret != "" && c.ClientSecretPath != "" {
		return errors.New("only one of client_secret and client_secret_path can be specified")
	}
	return nil
}

func (dh DataHallConfig) grpcValidateConfig(c ModuleConfig) error {
	if !dh.grpcEnabled() || dh.AgentCallHome {
		return nil
	}
	if dh.AgentGRPCAddr != "" {
		return c.validateAgentConfig(dh)
	}
	resolved := c.resolveGRPCConfig(dh)
	missing := []string{}
	if resolved.GRPCAuthority == "" {
		missing = append(missing, "admin_grpc_authority")
	}
	if resolved.ClientCertPath == "" {
		missing = append(missing, "admin_client_cert_path")
	}
	if resolved.ClientKeyPath == "" {
		missing = append(missing, "admin_client_key_path")
	}
	if resolved.RootCAPath == "" {
		missing = append(missing, "admin_root_ca_path")
	}
	if len(missing) > 0 {
		return fmt.Errorf("admin path enabled but missing: %v", missing)
	}
	return nil
}

func (c ModuleConfig) validateAgentConfig(dh DataHallConfig) error {
	missing := make([]string, 0, 4)
	if dh.AgentTLSServerName == "" {
		missing = append(missing, "agent_tls_server_name")
	}
	if c.AgentClientCertPath == "" {
		missing = append(missing, "agent_client_cert_path")
	}
	if c.AgentClientKeyPath == "" {
		missing = append(missing, "agent_client_key_path")
	}
	if c.AgentRootCAPath == "" {
		missing = append(missing, "agent_root_ca_path")
	}
	if len(missing) > 0 {
		return fmt.Errorf("agent relay configured but missing: %v", missing)
	}
	return nil
}

func (c ModuleConfig) scope() string {
	if c.Scope == "" {
		return "carbide"
	}
	return c.Scope
}

func (c ModuleConfig) requestTimeout() time.Duration {
	if c.RequestTimeout == "" {
		return 30 * time.Second
	}
	d, err := time.ParseDuration(c.RequestTimeout)
	if err != nil {
		panic(fmt.Sprintf("nico: invalid request_timeout %q (should have been caught by Validate): %v", c.RequestTimeout, err))
	}
	return d
}

// resolvedRESTConfig holds the chosen direct or Agent REST configuration.
type resolvedRESTConfig struct {
	RESTBaseURL    string
	Org            string
	RequestTimeout time.Duration
	AgentREST      *resolvedAgentRESTConfig
}

type resolvedAgentRESTConfig struct {
	URL            string
	TLSServerName  string
	ClientCertPath string
	ClientKeyPath  string
	RootCAPath     string
}

// resolveRESTConfig applies Agent routing and shared REST settings for one hall.
func (c *ModuleConfig) resolveRESTConfig(dh DataHallConfig) *resolvedRESTConfig {
	resolved := &resolvedRESTConfig{
		RESTBaseURL:    dh.RESTBaseURL,
		Org:            c.Org,
		RequestTimeout: c.requestTimeout(),
	}
	if dh.AgentRESTURL != "" {
		resolved.AgentREST = &resolvedAgentRESTConfig{
			URL:            dh.AgentRESTURL,
			TLSServerName:  dh.AgentTLSServerName,
			ClientCertPath: c.AgentClientCertPath,
			ClientKeyPath:  c.AgentClientKeyPath,
			RootCAPath:     c.AgentRootCAPath,
		}
	}
	return resolved
}
