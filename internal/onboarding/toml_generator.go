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
	"bytes"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

// envColorPattern restricts env_color to a CSS hex color. env_color is
// interpolated unescaped into the logo SVG (rendered as template.HTML), so a
// permissive value would let a tenant-create request persist scriptable markup.
var envColorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{3,8}$`)

// urlUnsafeChars flags characters that would let a base URL break out of the
// HTML/JS contexts it is interpolated into (the temporal-button innerHTML and
// dashboard links). Legitimate URLs percent-encode these.
var urlUnsafeChars = regexp.MustCompile(`[<>"'` + "`" + `\s]`)

// validateEnvColor rejects anything that is not a plain hex color.
func validateEnvColor(c string) error {
	if !envColorPattern.MatchString(c) {
		return fmt.Errorf("env_color must be a hex color like #76b900")
	}
	return nil
}

// validateBaseURL requires an http(s) URL with a host and no markup-breaking
// characters. Empty is allowed; callers apply their own default/omit rules.
func validateBaseURL(field, raw string) error {
	if raw == "" {
		return nil
	}
	if urlUnsafeChars.MatchString(raw) {
		return fmt.Errorf("%s must not contain spaces or the characters <>\"'`", field)
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%s must be a valid URL: %w", field, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("%s must be an http(s) URL", field)
	}
	if parsed.Host == "" {
		return fmt.Errorf("%s must include a host", field)
	}
	return nil
}

// moduleConfigEntry is a single module's name and config, for ordered encoding.
type moduleConfigEntry struct {
	Name   string
	Config modules.ModuleConfig
}

// Fallbacks applied when the request omits the corresponding top-level field.
// env_color and temporal_ui_base_url are threaded into many module
// constructors (env badge color, Temporal deep links), so they always emit a
// value; workflow_logs_base_url has no safe default and is omitted when unset.
const (
	defaultEnvColor          = "#76b900"
	defaultTemporalUIBaseURL = "http://localhost:8080/namespaces/default/"
)

// TenantConfigDefaults carries the public site-level values that new tenant
// configs inherit when the create request does not provide an override.
type TenantConfigDefaults struct {
	EnvColor            string
	TemporalUIBaseURL   string
	WorkflowLogsBaseURL string
}

// tenantTopLevel is the in-memory shape of the top-level TOML keys.
type tenantTopLevel struct {
	CSP                 string            `toml:"csp,omitempty"`
	Datacenter          string            `toml:"datacenter"`
	EnvColor            string            `toml:"env_color"`
	TemporalUIBaseURL   string            `toml:"temporal_ui_base_url"`
	WorkflowLogsBaseURL string            `toml:"workflow_logs_base_url,omitempty"`
	Secrets             map[string]string `toml:"secrets,omitempty"`
}

type rbacTOML struct {
	DefaultRole    string                    `toml:"default_role"`
	GroupMappings  []tenant.GroupMapping     `toml:"group_mappings,omitempty"`
	RoleMappings   []tenant.ClaimRoleMapping `toml:"role_mappings,omitempty"`
	ClientMappings []tenant.ClientMapping    `toml:"client_mappings,omitempty"`
}

// generateTenantConfigWithDefaults generates a TOML configuration string from
// the tenant request, module configs, and site-level fallback values.
func generateTenantConfigWithDefaults(req *createNewTenantRequest, moduleConfigs []moduleConfigEntry, defaults TenantConfigDefaults) (string, error) {
	if req == nil {
		return "", fmt.Errorf("request is required")
	}

	envColor := strings.TrimSpace(req.EnvColor)
	if envColor == "" {
		envColor = strings.TrimSpace(defaults.EnvColor)
		if envColor == "" {
			envColor = defaultEnvColor
		}
	}
	temporalUIBaseURL := strings.TrimSpace(req.TemporalUIBaseURL)
	if temporalUIBaseURL == "" {
		temporalUIBaseURL = strings.TrimSpace(defaults.TemporalUIBaseURL)
		if temporalUIBaseURL == "" {
			temporalUIBaseURL = defaultTemporalUIBaseURL
		}
	}
	workflowLogsBaseURL := strings.TrimSpace(req.WorkflowLogsBaseURL)
	if workflowLogsBaseURL == "" {
		workflowLogsBaseURL = strings.TrimSpace(defaults.WorkflowLogsBaseURL)
	}
	if err := validateEnvColor(envColor); err != nil {
		return "", err
	}
	if err := validateBaseURL("temporal_ui_base_url", temporalUIBaseURL); err != nil {
		return "", err
	}
	if err := validateBaseURL("workflow_logs_base_url", workflowLogsBaseURL); err != nil {
		return "", err
	}
	top := tenantTopLevel{
		CSP:                 req.CSP,
		Datacenter:          req.ClusterName,
		EnvColor:            envColor,
		TemporalUIBaseURL:   temporalUIBaseURL,
		WorkflowLogsBaseURL: workflowLogsBaseURL,
		Secrets:             req.Secrets,
	}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(top); err != nil {
		return "", fmt.Errorf("encode tenant top-level config: %w", err)
	}
	serializedConfig := strings.TrimSpace(buf.String())
	if req.RBAC != nil {
		rbacConfig, err := encodeRBACConfig(req.RBAC)
		if err != nil {
			return "", err
		}
		serializedConfig = serializedConfig + "\n\n" + rbacConfig
	}

	for _, entry := range moduleConfigs {
		if entry.Config == nil {
			continue
		}
		section, err := modules.EncodeModuleConfigSectionToTOML(entry.Name, entry.Config)
		if err != nil {
			return "", fmt.Errorf("encode module %q: %w", entry.Name, err)
		}
		serializedConfig = serializedConfig + "\n\n" + section
	}

	return serializedConfig, nil
}

func encodeRBACConfig(cfg *tenant.RBACConfig) (string, error) {
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(struct {
		RBAC rbacTOML `toml:"rbac"`
	}{RBAC: rbacTOMLValue(cfg)}); err != nil {
		return "", fmt.Errorf("encode rbac config: %w", err)
	}
	return strings.TrimSpace(buf.String()), nil
}

func rbacTOMLValue(cfg *tenant.RBACConfig) rbacTOML {
	return rbacTOML{
		DefaultRole:    cfg.DefaultRole,
		GroupMappings:  cfg.GroupMappings,
		RoleMappings:   cfg.ClaimRoleMappings,
		ClientMappings: cfg.ClientMappings,
	}
}
