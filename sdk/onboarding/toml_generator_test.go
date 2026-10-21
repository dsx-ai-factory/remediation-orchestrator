// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package onboarding

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/sebdah/goldie/v2"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
)

func TestGenerateTenantConfig_NilRequest(t *testing.T) {
	_, err := generateTenantConfigWithDefaults(nil, nil, TenantConfigDefaults{})
	if err == nil {
		t.Fatal("expected error for nil request")
	}
	if !strings.Contains(err.Error(), "request is required") {
		t.Errorf("got error %q", err.Error())
	}
}

func mustMarshalRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal raw: %v", err)
	}
	return b
}

// sshDepModuleInputs returns the module_configs entries for ssh's declared
// dependencies (command, noderegistry) so create-path fixtures satisfy
// checkModuleDependencies. See ssh.ModuleConfig.Dependencies.
func sshDepModuleInputs(t *testing.T) []moduleConfigInput {
	t.Helper()
	return []moduleConfigInput{
		{Module: "command", Config: mustMarshalRaw(t, map[string]any{"default_timeout": "30s", "execution_method": "ssh"})},
		{Module: "noderegistry", Config: mustMarshalRaw(t, map[string]any{})},
	}
}

func TestGenerateTenantConfig_SSH_ValidTOML(t *testing.T) {
	req := &createNewTenantRequest{
		DisplayName: "My Tenant",
		ClusterName: "my-cluster",
		CSP:         "on-prem",
		ClusterType: "ssh",
		ModuleConfigs: append([]moduleConfigInput{
			{
				Module: "ssh",
				Config: mustMarshalRaw(t, ssh.ModuleConfig{
					User:                 "maestro",
					GroupName:            "maestro-svc",
					DefaultPort:          "22",
					UseSSHAgent:          true,
					PrivateKeyPath:       "/etc/maestro/ssh/key",
					AllowInsecureHostKey: true,
					Jumpbox:              "jump.example.com:22",
				}),
			},
		}, sshDepModuleInputs(t)...),
	}
	moduleConfigs, err := moduleConfigsFromRequest(req)
	if err != nil {
		t.Fatalf("moduleConfigsFromRequest: %v", err)
	}
	out, err := generateTenantConfigWithDefaults(req, moduleConfigs, TenantConfigDefaults{})
	if err != nil {
		t.Fatalf("generateTenantConfig: %v", err)
	}
	var decoded struct {
		CSP        string `toml:"csp"`
		Datacenter string `toml:"datacenter"`
		Modules    struct {
			SSH struct {
				User                 string `toml:"user"`
				GroupName            string `toml:"group_name"`
				DefaultPort          string `toml:"default_port"`
				UseSSHAgent          bool   `toml:"use_ssh_agent"`
				PrivateKeyPath       string `toml:"private_key_path"`
				AllowInsecureHostKey bool   `toml:"allow_insecure_host_key"`
				Jumpbox              string `toml:"jumpbox"`
				ClientOptions        map[string]struct {
					IdentityFile string `toml:"identity_file"`
					Port         int    `toml:"port"`
				} `toml:"client_options"`
			} `toml:"ssh"`
		} `toml:"modules"`
	}
	if _, err := toml.Decode(out, &decoded); err != nil {
		t.Fatalf("generated TOML invalid: %v\noutput:\n%s", err, out)
	}
	if decoded.CSP != "on-prem" {
		t.Errorf("csp = %q, want on-prem", decoded.CSP)
	}
	if decoded.Datacenter != "my-cluster" {
		t.Errorf("datacenter = %q, want my-cluster", decoded.Datacenter)
	}
	if decoded.Modules.SSH.User != "maestro" {
		t.Errorf("modules.ssh.user = %q, want maestro", decoded.Modules.SSH.User)
	}
	if decoded.Modules.SSH.GroupName != "maestro-svc" {
		t.Errorf("modules.ssh.group_name = %q, want maestro-svc", decoded.Modules.SSH.GroupName)
	}
	if !decoded.Modules.SSH.UseSSHAgent {
		t.Error("modules.ssh.use_ssh_agent should be true")
	}
	if decoded.Modules.SSH.PrivateKeyPath != "/etc/maestro/ssh/key" {
		t.Errorf("modules.ssh.private_key_path = %q", decoded.Modules.SSH.PrivateKeyPath)
	}
	if !decoded.Modules.SSH.AllowInsecureHostKey {
		t.Error("modules.ssh.allow_insecure_host_key should be true")
	}
	if decoded.Modules.SSH.Jumpbox != "jump.example.com:22" {
		t.Errorf("modules.ssh.jumpbox = %q", decoded.Modules.SSH.Jumpbox)
	}
}

func TestGenerateTenantConfig_Kubernetes_ValidTOML(t *testing.T) {
	req := &createNewTenantRequest{
		DisplayName: "K8s Tenant",
		ClusterName: "k8s-cluster",
		CSP:         "aws",
		ClusterType: "kubernetes",
		ModuleConfigs: []moduleConfigInput{
			{
				Module: "kubernetes",
				Config: mustMarshalRaw(t, kubernetes.ModuleConfig{
					KubeConfigPath:          "/etc/maestro/kubeconfig",
					SyncNodesInterval:       "5m",
					CRStatusPollingInterval: "30s",
					DomainLabelKey:          "nvidia.com/domain",
				}),
			},
		},
	}
	moduleConfigs, err := moduleConfigsFromRequest(req)
	if err != nil {
		t.Fatalf("moduleConfigsFromRequest: %v", err)
	}
	out, err := generateTenantConfigWithDefaults(req, moduleConfigs, TenantConfigDefaults{})
	if err != nil {
		t.Fatalf("generateTenantConfig: %v", err)
	}
	var decoded struct {
		CSP        string `toml:"csp"`
		Datacenter string `toml:"datacenter"`
		Modules    struct {
			Kubernetes struct {
				KubeConfigPath          string `toml:"kube_config_path"`
				SyncNodesInterval       string `toml:"sync_nodes_interval"`
				CRStatusPollingInterval string `toml:"cr_status_polling_interval"`
				DomainLabelKey          string `toml:"domain_label_key"`
			} `toml:"kubernetes"`
		} `toml:"modules"`
	}
	if _, err := toml.Decode(out, &decoded); err != nil {
		t.Fatalf("generated TOML invalid: %v\noutput:\n%s", err, out)
	}
	if decoded.CSP != "aws" {
		t.Errorf("csp = %q, want aws", decoded.CSP)
	}
	if decoded.Datacenter != "k8s-cluster" {
		t.Errorf("datacenter = %q, want k8s-cluster", decoded.Datacenter)
	}
	if decoded.Modules.Kubernetes.KubeConfigPath != "/etc/maestro/kubeconfig" {
		t.Errorf("modules.kubernetes.kube_config_path = %q, want /etc/maestro/kubeconfig", decoded.Modules.Kubernetes.KubeConfigPath)
	}
	if decoded.Modules.Kubernetes.SyncNodesInterval != "5m" {
		t.Errorf("modules.kubernetes.sync_nodes_interval = %q, want 5m", decoded.Modules.Kubernetes.SyncNodesInterval)
	}
	if decoded.Modules.Kubernetes.CRStatusPollingInterval != "30s" {
		t.Errorf("modules.kubernetes.cr_status_polling_interval = %q, want 30s", decoded.Modules.Kubernetes.CRStatusPollingInterval)
	}
	if decoded.Modules.Kubernetes.DomainLabelKey != "nvidia.com/domain" {
		t.Errorf("modules.kubernetes.domain_label_key = %q, want nvidia.com/domain", decoded.Modules.Kubernetes.DomainLabelKey)
	}
}

func TestGenerateTenantConfig_History_ValidTOML(t *testing.T) {
	req := &createNewTenantRequest{
		DisplayName: "History Tenant",
		ClusterName: "history-cluster",
		CSP:         "on-prem",
		ClusterType: "ssh",
		ModuleConfigs: []moduleConfigInput{
			{
				Module: "history",
				Config: mustMarshalRaw(t, history.ModuleConfig{
					ProviderIssueBaseURL: "https://provider.example.com/issues/",
					ProviderIssuePrefix:  "SDO-",
					JiraIssueBaseURL:     "https://jira.example.com/browse/",
					JiraIssueProjects:    []string{"PROJ1", "PROJ2"},
				}),
			},
		},
	}
	moduleConfigs, err := moduleConfigsFromRequest(req)
	if err != nil {
		t.Fatalf("moduleConfigsFromRequest: %v", err)
	}
	out, err := generateTenantConfigWithDefaults(req, moduleConfigs, TenantConfigDefaults{})
	if err != nil {
		t.Fatalf("generateTenantConfig: %v", err)
	}
	var decoded struct {
		CSP        string `toml:"csp"`
		Datacenter string `toml:"datacenter"`
		Modules    struct {
			History struct {
				ProviderIssueBaseURL string   `toml:"provider_issue_base_url"`
				ProviderIssuePrefix  string   `toml:"provider_issue_prefix"`
				JiraIssueBaseURL     string   `toml:"jira_issue_base_url"`
				JiraIssueProjects    []string `toml:"jira_issue_projects"`
			} `toml:"history"`
		} `toml:"modules"`
	}
	if _, err := toml.Decode(out, &decoded); err != nil {
		t.Fatalf("generated TOML invalid: %v\noutput:\n%s", err, out)
	}
	if decoded.CSP != "on-prem" {
		t.Errorf("csp = %q, want on-prem", decoded.CSP)
	}
	if decoded.Datacenter != "history-cluster" {
		t.Errorf("datacenter = %q, want history-cluster", decoded.Datacenter)
	}
	if decoded.Modules.History.ProviderIssueBaseURL != "https://provider.example.com/issues/" {
		t.Errorf("modules.history.provider_issue_base_url = %q", decoded.Modules.History.ProviderIssueBaseURL)
	}
	if decoded.Modules.History.ProviderIssuePrefix != "SDO-" {
		t.Errorf("modules.history.provider_issue_prefix = %q", decoded.Modules.History.ProviderIssuePrefix)
	}
	if decoded.Modules.History.JiraIssueBaseURL != "https://jira.example.com/browse/" {
		t.Errorf("modules.history.jira_issue_base_url = %q", decoded.Modules.History.JiraIssueBaseURL)
	}
	if len(decoded.Modules.History.JiraIssueProjects) != 2 || decoded.Modules.History.JiraIssueProjects[0] != "PROJ1" || decoded.Modules.History.JiraIssueProjects[1] != "PROJ2" {
		t.Errorf("modules.history.jira_issue_projects = %v, want [PROJ1 PROJ2]", decoded.Modules.History.JiraIssueProjects)
	}
}

func TestGenerateTenantConfig_ExampleOutput(t *testing.T) {
	req := &createNewTenantRequest{
		DisplayName: "My Tenant",
		ClusterName: "my-cluster",
		CSP:         "on-prem",
		ClusterType: "ssh",
		ModuleConfigs: append([]moduleConfigInput{
			{Module: "ssh", Config: mustMarshalRaw(t, ssh.ModuleConfig{
				User:                 "maestro",
				GroupName:            "maestro-svc",
				DefaultPort:          "22",
				UseSSHAgent:          true,
				PrivateKeyPath:       "/etc/maestro/ssh/key",
				AllowInsecureHostKey: true,
				Jumpbox:              "jump.example.com:22",
			})},
		}, sshDepModuleInputs(t)...),
	}
	moduleConfigs, err := moduleConfigsFromRequest(req)
	if err != nil {
		t.Fatalf("moduleConfigsFromRequest: %v", err)
	}
	out, err := generateTenantConfigWithDefaults(req, moduleConfigs, TenantConfigDefaults{})
	if err != nil {
		t.Fatalf("generateTenantConfig: %v", err)
	}

	g := goldie.New(t)
	g.Assert(t, "TestGenerateTenantConfig_ExampleOutput", []byte(out))
}

func TestGenerateTenantConfig_TopLevelOverridesAndOmission(t *testing.T) {
	decodeTop := func(t *testing.T, out string) map[string]any {
		t.Helper()
		var top map[string]any
		if _, err := toml.Decode(out, &top); err != nil {
			t.Fatalf("generated TOML invalid: %v\noutput:\n%s", err, out)
		}
		return top
	}

	t.Run("defaults when unset", func(t *testing.T) {
		req := &createNewTenantRequest{DisplayName: "Tenant", ClusterName: "c", CSP: "on-prem", ClusterType: "ssh"}
		out, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{})
		if err != nil {
			t.Fatalf("generateTenantConfig: %v", err)
		}
		top := decodeTop(t, out)
		if top["env_color"] != defaultEnvColor {
			t.Errorf("env_color = %v, want %q", top["env_color"], defaultEnvColor)
		}
		if top["temporal_ui_base_url"] != defaultTemporalUIBaseURL {
			t.Errorf("temporal_ui_base_url = %v, want %q", top["temporal_ui_base_url"], defaultTemporalUIBaseURL)
		}
		if _, ok := top["workflow_logs_base_url"]; ok {
			t.Errorf("workflow_logs_base_url should be omitted when unset, got %v", top["workflow_logs_base_url"])
		}
	})

	t.Run("inherits site defaults when request values are unset", func(t *testing.T) {
		req := &createNewTenantRequest{DisplayName: "Tenant", ClusterName: "c"}
		out, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{
			EnvColor:            "#123456",
			TemporalUIBaseURL:   "https://site.example.com/temporal/",
			WorkflowLogsBaseURL: "https://site.example.com/logs/",
		})
		if err != nil {
			t.Fatalf("generateTenantConfigWithDefaults: %v", err)
		}
		top := decodeTop(t, out)
		if top["env_color"] != "#123456" {
			t.Errorf("env_color = %v, want #123456", top["env_color"])
		}
		if top["temporal_ui_base_url"] != "https://site.example.com/temporal/" {
			t.Errorf("temporal_ui_base_url = %v", top["temporal_ui_base_url"])
		}
		if top["workflow_logs_base_url"] != "https://site.example.com/logs/" {
			t.Errorf("workflow_logs_base_url = %v", top["workflow_logs_base_url"])
		}
	})

	t.Run("omits optional provider when unset", func(t *testing.T) {
		req := &createNewTenantRequest{DisplayName: "Tenant", ClusterName: "c"}
		out, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{})
		if err != nil {
			t.Fatalf("generateTenantConfig: %v", err)
		}
		top := decodeTop(t, out)
		if _, ok := top["csp"]; ok {
			t.Errorf("csp should be omitted when unset, got %v", top["csp"])
		}
	})

	t.Run("request values override defaults", func(t *testing.T) {
		req := &createNewTenantRequest{
			DisplayName: "Tenant", ClusterName: "c", CSP: "nscale", ClusterType: "slurm",
			EnvColor:            "#000000",
			TemporalUIBaseURL:   "https://maestro.example.teleport.sh/temporal/namespaces/default/",
			WorkflowLogsBaseURL: "https://logs.example.com/",
		}
		out, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{})
		if err != nil {
			t.Fatalf("generateTenantConfig: %v", err)
		}
		top := decodeTop(t, out)
		if top["env_color"] != "#000000" {
			t.Errorf("env_color = %v, want #000000", top["env_color"])
		}
		if top["temporal_ui_base_url"] != "https://maestro.example.teleport.sh/temporal/namespaces/default/" {
			t.Errorf("temporal_ui_base_url = %v", top["temporal_ui_base_url"])
		}
		if top["workflow_logs_base_url"] != "https://logs.example.com/" {
			t.Errorf("workflow_logs_base_url = %v", top["workflow_logs_base_url"])
		}
	})

	t.Run("request values override site defaults", func(t *testing.T) {
		req := &createNewTenantRequest{
			DisplayName:         "Tenant",
			ClusterName:         "c",
			EnvColor:            "#000000",
			TemporalUIBaseURL:   "https://tenant.example.com/temporal/",
			WorkflowLogsBaseURL: "https://tenant.example.com/logs/",
		}
		out, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{
			EnvColor:            "not-a-color",
			TemporalUIBaseURL:   "not-a-url",
			WorkflowLogsBaseURL: "also-not-a-url",
		})
		if err != nil {
			t.Fatalf("generateTenantConfigWithDefaults: %v", err)
		}
		top := decodeTop(t, out)
		if top["env_color"] != req.EnvColor {
			t.Errorf("env_color = %v, want %q", top["env_color"], req.EnvColor)
		}
		if top["temporal_ui_base_url"] != req.TemporalUIBaseURL {
			t.Errorf("temporal_ui_base_url = %v, want %q", top["temporal_ui_base_url"], req.TemporalUIBaseURL)
		}
		if top["workflow_logs_base_url"] != req.WorkflowLogsBaseURL {
			t.Errorf("workflow_logs_base_url = %v, want %q", top["workflow_logs_base_url"], req.WorkflowLogsBaseURL)
		}
	})
}

func TestGenerateTenantConfig_ValidatesTopLevelFields(t *testing.T) {
	base := func() *createNewTenantRequest {
		return &createNewTenantRequest{DisplayName: "tenant", ClusterName: "c", CSP: "on-prem", ClusterType: "ssh"}
	}
	t.Run("rejects scriptable env_color", func(t *testing.T) {
		req := base()
		req.EnvColor = `#000"><script>alert(1)</script>`
		if _, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{}); err == nil {
			t.Fatal("expected error for scriptable env_color")
		}
	})
	t.Run("rejects javascript temporal url", func(t *testing.T) {
		req := base()
		req.TemporalUIBaseURL = "javascript:alert(1)"
		if _, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{}); err == nil {
			t.Fatal("expected error for javascript: url")
		}
	})
	t.Run("rejects url with markup characters", func(t *testing.T) {
		req := base()
		req.WorkflowLogsBaseURL = `https://x/"><img src=x>`
		if _, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{}); err == nil {
			t.Fatal("expected error for url with markup characters")
		}
	})
	t.Run("accepts valid hex color and http(s) urls", func(t *testing.T) {
		req := base()
		req.EnvColor = "#000000"
		req.TemporalUIBaseURL = "https://maestro.example.teleport.sh/temporal/namespaces/default/"
		req.WorkflowLogsBaseURL = "https://logs.example.com/"
		if _, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{}); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("rejects unsafe inherited site value", func(t *testing.T) {
		req := base()
		_, err := generateTenantConfigWithDefaults(req, nil, TenantConfigDefaults{
			WorkflowLogsBaseURL: `https://x/"><img src=x>`,
		})
		if err == nil || !strings.Contains(err.Error(), "workflow_logs_base_url") {
			t.Fatalf("error = %v, want workflow_logs_base_url validation error", err)
		}
	})
}

// TestModuleConfigsFromRequest_ValidatesNoSmokeTestModules guards the eager
// validation path for modules that cannot rely on a smoke test to reject an
// incomplete configuration.
func TestModuleConfigsFromRequest_ValidatesNoSmokeTestModules(t *testing.T) {
	t.Run("rejects partial command", func(t *testing.T) {
		req := &createNewTenantRequest{ModuleConfigs: []moduleConfigInput{
			{Module: "command", Config: mustMarshalRaw(t, command.ModuleConfig{DefaultTimeout: "30s"})},
		}}
		if _, err := moduleConfigsFromRequest(req); err == nil {
			t.Fatal("expected validation error for command missing execution_method")
		}
	})
	t.Run("accepts valid command", func(t *testing.T) {
		req := &createNewTenantRequest{ModuleConfigs: []moduleConfigInput{
			{Module: "command", Config: mustMarshalRaw(t, command.ModuleConfig{DefaultTimeout: "30s", ExecutionMethod: "ssh"})},
		}}
		if _, err := moduleConfigsFromRequest(req); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	t.Run("skips empty default config", func(t *testing.T) {
		req := &createNewTenantRequest{ModuleConfigs: []moduleConfigInput{
			{Module: "command", Config: mustMarshalRaw(t, map[string]any{})},
		}}
		if _, err := moduleConfigsFromRequest(req); err != nil {
			t.Fatalf("unexpected error for empty config: %v", err)
		}
	})
}

func TestModuleConfigsFromRequest_EmptyModuleConfigs(t *testing.T) {
	req := &createNewTenantRequest{
		DisplayName:   "Tenant",
		ClusterName:   "cluster",
		CSP:           "aws",
		ClusterType:   "ssh",
		ModuleConfigs: nil,
	}
	entries, err := moduleConfigsFromRequest(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected empty entries, got %d", len(entries))
	}
}

func TestModuleConfigsFromRequest_MissingConfig(t *testing.T) {
	req := &createNewTenantRequest{
		DisplayName: "Tenant",
		ClusterName: "cluster",
		CSP:         "aws",
		ClusterType: "ssh",
		ModuleConfigs: []moduleConfigInput{
			{Module: "ssh", Config: nil},
		},
	}
	_, err := moduleConfigsFromRequest(req)
	if err == nil {
		t.Fatal("expected error when ssh entry has nil config")
	}
}

func TestModuleConfigsFromRequest_UnknownModule(t *testing.T) {
	req := &createNewTenantRequest{
		DisplayName: "Tenant",
		ClusterName: "cluster",
		CSP:         "aws",
		ClusterType: "not-a-real-module",
		ModuleConfigs: []moduleConfigInput{
			{Module: "not-a-real-module", Config: json.RawMessage(`{}`)},
		},
	}
	_, err := moduleConfigsFromRequest(req)
	if err == nil {
		t.Fatal("expected error for unknown module")
	}
	if !strings.Contains(err.Error(), "unknown module") {
		t.Errorf("got error %q, want it to contain 'unknown module'", err.Error())
	}
}

// TestParseModuleConfigsTOML_NestedSSH ensures that a nested SSH section pasted
// from an existing Remediation Orchestrator deployment values.yaml (with [ssh.teleport],
// [ssh.teleport.labels], and multiple [ssh.client_options.*] tables) can be
// parsed via the advanced config TOML path and round-tripped into the ssh
// module config struct with the same shape a direct TOML decode would give.
func TestParseModuleConfigsTOML_NestedSSH(t *testing.T) {
	src := `
[ssh]
user = "svc-maestro-ssh-sudo"
group_name = "maestro-svc-users"
known_hosts_file = "/etc/maestro/ssh/known_hosts"
jumpbox = "ssh-jumpbox.example.com"
jumpbox_to_worker_options = "worker"

[ssh.teleport]
identity_path = "/etc/tbot/identity/identity"
proxy_address = "teleport.example.com:443"

[ssh.teleport.labels]
cluster = "example-cluster"

[ssh.client_options.default]
identity_file = "/etc/maestro/ssh/id_rsa"
known_hosts_file = "/etc/maestro/ssh/known_hosts"
port = 22

[ssh.client_options.worker]
user = "root"
identity_file = "/etc/maestro/ssh/id_rsa"
known_hosts_file = "/etc/maestro/ssh/known_hosts"
port = 2223
`

	inputs, err := parseModuleConfigsTOML(src)
	if err != nil {
		t.Fatalf("parseModuleConfigsTOML: %v", err)
	}
	if len(inputs) != 1 {
		t.Fatalf("inputs = %d entries, want 1", len(inputs))
	}
	if inputs[0].Module != "ssh" {
		t.Fatalf("inputs[0].Module = %q, want %q", inputs[0].Module, "ssh")
	}

	// Dispatch via the real module registry so we exercise the same path the
	// create-tenant handler uses.
	cfg, err := inputs[0].converter()
	if err != nil {
		t.Fatalf("converter: %v", err)
	}
	sshCfg, ok := cfg.(*ssh.ModuleConfig)
	if !ok {
		t.Fatalf("cfg is %T, want *ssh.ModuleConfig", cfg)
	}

	if sshCfg.User != "svc-maestro-ssh-sudo" {
		t.Errorf("user = %q", sshCfg.User)
	}
	if sshCfg.GroupName != "maestro-svc-users" {
		t.Errorf("group_name = %q", sshCfg.GroupName)
	}
	if sshCfg.Jumpbox != "ssh-jumpbox.example.com" {
		t.Errorf("jumpbox = %q", sshCfg.Jumpbox)
	}
	if sshCfg.JumpboxToWorkerOptions != "worker" {
		t.Errorf("jumpbox_to_worker_options = %q", sshCfg.JumpboxToWorkerOptions)
	}
	if sshCfg.Teleport.IdentityPath != "/etc/tbot/identity/identity" {
		t.Errorf("teleport.identity_path = %q", sshCfg.Teleport.IdentityPath)
	}
	if sshCfg.Teleport.ProxyAddress != "teleport.example.com:443" {
		t.Errorf("teleport.proxy_address = %q", sshCfg.Teleport.ProxyAddress)
	}
	if got := sshCfg.Teleport.Labels["cluster"]; got != "example-cluster" {
		t.Errorf("teleport.labels[cluster] = %q", got)
	}
	def, ok := sshCfg.ClientOptions["default"]
	if !ok {
		t.Fatal("client_options.default missing")
	}
	if def.IdentityFile != "/etc/maestro/ssh/id_rsa" {
		t.Errorf("client_options.default.identity_file = %q", def.IdentityFile)
	}
	if def.KnownHostsFile == nil || *def.KnownHostsFile != "/etc/maestro/ssh/known_hosts" {
		t.Errorf("client_options.default.known_hosts_file = %v", def.KnownHostsFile)
	}
	if def.Port != 22 {
		t.Errorf("client_options.default.port = %d", def.Port)
	}
	worker, ok := sshCfg.ClientOptions["worker"]
	if !ok {
		t.Fatal("client_options.worker missing")
	}
	if worker.User != "root" {
		t.Errorf("client_options.worker.user = %q", worker.User)
	}
	if worker.Port != 2223 {
		t.Errorf("client_options.worker.port = %d", worker.Port)
	}
}

func TestSlurmBreakfixPoliciesOnboardingInputs(t *testing.T) {
	tests := []struct {
		name  string
		input func(t *testing.T) *moduleConfigInput
	}{
		{
			name: "form JSON",
			input: func(t *testing.T) *moduleConfigInput {
				t.Helper()
				return &moduleConfigInput{
					Module: "slurm",
					Config: json.RawMessage(`{
						"breakfix_policies": {
							"breakfix_reservation": "breakfix",
							"allowed_ingest_reservations": ["ingest-a", "ingest-b"]
						}
					}`),
				}
			},
		},
		{
			name: "advanced TOML",
			input: func(t *testing.T) *moduleConfigInput {
				t.Helper()
				inputs, err := parseModuleConfigsTOML(`
[slurm.breakfix_policies]
breakfix_reservation = "breakfix"
allowed_ingest_reservations = ["ingest-a", "ingest-b"]
`)
				if err != nil {
					t.Fatalf("parseModuleConfigsTOML: %v", err)
				}
				if len(inputs) != 1 {
					t.Fatalf("inputs = %d entries, want 1", len(inputs))
				}
				return &inputs[0]
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config, err := test.input(t).converter()
			if err != nil {
				t.Fatalf("converter: %v", err)
			}
			slurmConfig, ok := config.(*slurm.ModuleConfig)
			if !ok {
				t.Fatalf("config is %T, want *slurm.ModuleConfig", config)
			}
			policies := slurmConfig.BreakfixPolicies
			if policies.BreakfixReservation != "breakfix" {
				t.Errorf("BreakfixReservation = %q, want breakfix", policies.BreakfixReservation)
			}
			if got := policies.AllowedIngestReservations; len(got) != 2 || got[0] != "ingest-a" || got[1] != "ingest-b" {
				t.Errorf("AllowedIngestReservations = %v, want [ingest-a ingest-b]", got)
			}
		})
	}
}

// TestParseModuleConfigsTOML_MultipleModulesOrderPreserved makes sure that
// pasting more than one top-level module table results in one entry per module,
// in document order, so ordering-sensitive generation stays stable.
func TestParseModuleConfigsTOML_MultipleModulesOrderPreserved(t *testing.T) {
	src := `
[ssh]
user = "a"

[other]
foo = "bar"

[ssh.teleport]
identity_path = "x"
`
	inputs, err := parseModuleConfigsTOML(src)
	if err != nil {
		t.Fatalf("parseModuleConfigsTOML: %v", err)
	}
	gotNames := []string{}
	for _, in := range inputs {
		gotNames = append(gotNames, in.Module)
	}
	wantNames := []string{"ssh", "other"}
	if len(gotNames) != len(wantNames) {
		t.Fatalf("module names = %v, want %v", gotNames, wantNames)
	}
	for i, want := range wantNames {
		if gotNames[i] != want {
			t.Errorf("module[%d] = %q, want %q", i, gotNames[i], want)
		}
	}
}

func TestParseModuleConfigsTOML_RejectsFullConfigModulePrefix(t *testing.T) {
	_, err := parseModuleConfigsTOML("[modules.monitor]\n")
	if err == nil || !strings.Contains(err.Error(), "use [monitor] instead of [modules.monitor]") {
		t.Fatalf("parseModuleConfigsTOML() error = %v, want module header guidance", err)
	}
}

func TestValidateActivatableTenantConfig_RejectsNestedModules(t *testing.T) {
	err := validateActivatableTenantConfig("[modules.modules.monitor]\n")
	if err == nil || !strings.Contains(err.Error(), "nested [modules.modules] table") {
		t.Fatalf("validateActivatableTenantConfig() error = %v, want nested module rejection", err)
	}
}

func TestModuleConfigsFromRequest_EmptyModuleName(t *testing.T) {
	req := &createNewTenantRequest{
		DisplayName: "Tenant",
		ClusterName: "cluster",
		CSP:         "aws",
		ClusterType: "ssh",
		ModuleConfigs: []moduleConfigInput{
			{Module: "", Config: mustMarshalRaw(t, ssh.ModuleConfig{User: "u"})},
		},
	}
	_, err := moduleConfigsFromRequest(req)
	if err == nil {
		t.Fatal("expected error for empty module name")
	}
	if !strings.Contains(err.Error(), "non-empty module name") {
		t.Errorf("got error %q", err.Error())
	}
}
