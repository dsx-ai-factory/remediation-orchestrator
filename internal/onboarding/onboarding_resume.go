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
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	tenantconfig "github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

type onboardingResumeModuleStatus struct {
	ConfigID int64                `json:"config_id"`
	Passed   bool                 `json:"passed"`
	Skipped  bool                 `json:"skipped"`
	Results  []smokeTestResultDTO `json:"results"`
}

type onboardingResumeData struct {
	TenantUUID             string                                  `json:"tenant_uuid"`
	ID                     string                                  `json:"id"`
	DisplayName            string                                  `json:"display_name"`
	ClusterName            string                                  `json:"cluster_name"`
	CSP                    string                                  `json:"csp"`
	ClusterType            string                                  `json:"cluster_type"`
	CreatedBy              string                                  `json:"created_by"`
	Stage                  string                                  `json:"stage"`
	SelectedModules        []string                                `json:"selected_modules"`
	ConfigValidationStatus string                                  `json:"config_validation_status,omitempty"`
	Modules                map[string]map[string]any               `json:"modules"`
	ModuleState            map[string]onboardingResumeModuleStatus `json:"module_state"`
	Editing                bool                                    `json:"editing,omitempty"`
	BaseConfigID           int64                                   `json:"base_config_id,omitempty"`
	AdvancedTOML           string                                  `json:"advanced_toml,omitempty"`
	RBAC                   *tenantconfig.RBACConfig                `json:"rbac,omitempty"`
	Secrets                map[string]string                       `json:"secrets,omitempty"`
}

func (s *Server) loadOnboardingResume(ctx context.Context, tenant *tenantstore.Tenant) (*onboardingResumeData, error) {
	configs, err := s.store.ListConfigs(ctx, tenant.UUID)
	if err != nil {
		return nil, fmt.Errorf("list onboarding configs: %w", err)
	}
	if len(configs) == 0 {
		return buildOnboardingResumeData(tenant, nil, false, nil), nil
	}
	return s.loadOnboardingData(ctx, tenant, configs[0], false)
}

func (s *Server) loadOnboardingEdit(ctx context.Context, tenant *tenantstore.Tenant) (*onboardingResumeData, error) {
	active, err := s.store.GetActiveConfig(ctx, tenant.UUID)
	if err != nil {
		return nil, fmt.Errorf("get active config for edit: %w", err)
	}
	return s.loadOnboardingData(ctx, tenant, active, true)
}

func buildOnboardingResumeData(tenant *tenantstore.Tenant, config *tenantstore.TenantConfig, editing bool, modulesConfig map[string]map[string]any) *onboardingResumeData {
	resume := &onboardingResumeData{
		TenantUUID:      tenant.UUID.String(),
		ID:              derefStr(tenant.ID),
		DisplayName:     derefStr(tenant.DisplayName),
		ClusterName:     derefStr(tenant.ClusterName),
		CSP:             derefStr(tenant.CSP),
		ClusterType:     derefStr(tenant.ClusterType),
		CreatedBy:       derefStr(tenant.CreatedBy),
		Stage:           "select",
		SelectedModules: append([]string(nil), tenant.OnboardingSelectedModules...),
		Modules:         map[string]map[string]any{},
		ModuleState:     map[string]onboardingResumeModuleStatus{},
		Editing:         editing,
	}
	if editing {
		resume.Stage = "general"
		if config != nil {
			resume.BaseConfigID = config.ID
		}
	} else if resume.ID == "" || resume.DisplayName == "" || resume.ClusterName == "" {
		resume.Stage = "general"
	} else if len(resume.SelectedModules) > 0 {
		resume.Stage = "configure"
	}
	if modulesConfig != nil {
		resume.Modules = modulesConfig
	}
	return resume
}

func (s *Server) loadOnboardingData(ctx context.Context, tenant *tenantstore.Tenant, config *tenantstore.TenantConfig, editing bool) (*onboardingResumeData, error) {
	resume := buildOnboardingResumeData(tenant, config, editing, nil)
	resume.ConfigValidationStatus = string(config.ValidationStatus)
	var decoded struct {
		Datacenter string                    `toml:"datacenter"`
		CSP        string                    `toml:"csp"`
		Modules    map[string]map[string]any `toml:"modules"`
		RBAC       *tenantconfig.RBACConfig  `toml:"rbac"`
		Secrets    map[string]string         `toml:"secrets"`
	}
	if _, err := toml.Decode(config.ConfigTOML, &decoded); err != nil {
		return nil, fmt.Errorf("decode onboarding config: %w", err)
	}
	if editing {
		if decoded.Datacenter != "" {
			resume.ClusterName = decoded.Datacenter
		}
		resume.CSP = decoded.CSP
	}
	resume.RBAC = decoded.RBAC
	resume.Secrets = decoded.Secrets
	if decoded.Modules == nil {
		return resume, nil
	}
	resume.Modules = make(map[string]map[string]any, len(decoded.Modules))
	advancedModules := make(map[string]map[string]any)
	for moduleName, moduleConfig := range decoded.Modules {
		_, hasForm := modules.GetModuleConfigDescriptor(moduleName)
		if !editing || hasForm {
			resume.Modules[moduleName] = moduleConfig
		} else {
			advancedModules[moduleName] = moduleConfig
		}
	}
	if len(advancedModules) > 0 {
		var advanced bytes.Buffer
		encoder := toml.NewEncoder(&advanced)
		encoder.Indent = ""
		if err := encoder.Encode(advancedModules); err != nil {
			return nil, fmt.Errorf("encode advanced module config: %w", err)
		}
		resume.AdvancedTOML = strings.TrimSpace(advanced.String())
	}
	selected := make(map[string]bool, len(resume.SelectedModules)+len(resume.Modules))
	for _, moduleName := range resume.SelectedModules {
		selected[moduleName] = true
	}
	if editing || len(resume.SelectedModules) == 0 {
		for moduleName := range resume.Modules {
			if selected[moduleName] {
				continue
			}
			resume.SelectedModules = append(resume.SelectedModules, moduleName)
			selected[moduleName] = true
		}
		sort.Strings(resume.SelectedModules)
	}
	if !editing && resume.Stage != "general" && len(resume.Modules) > 0 {
		resume.Stage = "configure"
	}

	resultsByModule := make(map[string][]smokeTestResultDTO)
	if s.smokeStore != nil {
		results, err := s.assembleSmokeTestResults(ctx, tenant.UUID, config.ID, config.ConfigTOML)
		if err != nil {
			return nil, fmt.Errorf("load onboarding smoke tests: %w", err)
		}
		for _, result := range results {
			resultsByModule[result.ModuleName] = append(resultsByModule[result.ModuleName], result)
		}
	}

	configFinalizable := editing || isResumeConfigFinalizable(config.ValidationStatus)
	for moduleName := range resume.Modules {
		moduleResults := resultsByModule[moduleName]
		registeredTests := modules.ListSmokeTestsForModule(moduleName)
		passed := configFinalizable && len(registeredTests) == 0
		skipped := false
		if configFinalizable && len(moduleResults) == len(registeredTests) && len(moduleResults) > 0 {
			passed = true
			skipped = true
			for _, result := range moduleResults {
				if !strings.EqualFold(result.Status, string(modules.SmokeTestPassed)) {
					passed = false
				}
				if !strings.EqualFold(result.Status, string(modules.SmokeTestSkipped)) {
					skipped = false
				}
			}
		}
		resume.ModuleState[moduleName] = onboardingResumeModuleStatus{
			ConfigID: config.ID,
			Passed:   passed,
			Skipped:  skipped,
			Results:  moduleResults,
		}
	}
	return resume, nil
}

func isResumeConfigFinalizable(status tenantstore.ConfigValidationStatus) bool {
	switch status {
	case tenantstore.ConfigValidationPassed, tenantstore.ConfigValidationValidated, tenantstore.ConfigValidationActive:
		return true
	default:
		return false
	}
}
