// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/insights"
)

const insightsPolicyConfig = `
[modules.history]
[modules.metrics]
[modules.insights]
nvl_hosts_per_domain = 18
nvl_gpu_per_host = 4
[modules.insights.automation_policy]
excluded_reason_prefixes = ["[OPS]"]
reason_markers = ["[AUTO]"]
[modules.insights.domain_policy]
hostname_like = "rack%"
group_delimiter = "-"
group_part = 1
unavailable_state_pattern = "(DOWN|DRAIN)"
unavailable_reservation_pattern = "^ops_"
`

func TestInsightsLoadsPolicyTables(t *testing.T) {
	parsed, err := NewConfigFromTOML(insightsPolicyConfig)
	if err != nil {
		t.Fatal(err)
	}
	var static insights.ModuleConfig
	if decodeErr := parsed.GetModuleConfig(insights.ModuleName, &static); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	dynamic, err := getConfig[insights.ModuleConfig](parsed, insights.ModuleName)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(&static, dynamic) {
		t.Fatal("static and dynamic loaders decoded insights differently")
	}
	wantAutomation := insights.AutomationPolicy{ExcludedReasonPrefixes: []string{"[OPS]"}, ReasonMarkers: []string{"[AUTO]"}}
	if !reflect.DeepEqual(dynamic.AutomationPolicy, wantAutomation) {
		t.Errorf("automation_policy = %+v, want %+v", dynamic.AutomationPolicy, wantAutomation)
	}
	wantDomain := insights.DomainPolicy{HostnameLike: "rack%", GroupDelimiter: "-", GroupPart: 1, UnavailableStatePattern: "(DOWN|DRAIN)", UnavailableReservationPattern: "^ops_"}
	if dynamic.DomainPolicy != wantDomain {
		t.Errorf("domain_policy = %+v, want %+v", dynamic.DomainPolicy, wantDomain)
	}
	if _, loadErr := loadStaticModulesFromTOMLForTest(t, insightsPolicyConfig); loadErr != nil {
		t.Fatal(loadErr)
	}
	loader := modules.NewLoader(moduleSpecs(parsed, NoopModuleInfra())...)
	if _, loadErr := loader.LoadByName(insights.ModuleName); loadErr != nil {
		t.Fatal(loadErr)
	}
}

func TestInsightsRejectsInvalidDomainPattern(t *testing.T) {
	parsed, err := NewConfigFromTOML(`
[modules.insights.domain_policy]
group_delimiter = "-"
unavailable_reservation_pattern = "("
`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := getConfig[insights.ModuleConfig](parsed, insights.ModuleName); err == nil || !strings.Contains(err.Error(), "unavailable_reservation_pattern") {
		t.Errorf("getConfig() error = %v, want it to name unavailable_reservation_pattern", err)
	}
}
