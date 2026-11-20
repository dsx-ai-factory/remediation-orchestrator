// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package akamai

import (
	"encoding/json"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type recordingWorker struct {
	worker.Worker
	activities map[string]any
	workflows  int
}

func (w *recordingWorker) RegisterActivity(name string, fn any) { w.activities[name] = fn }
func (w *recordingWorker) RegisterWorkflow(string, any)         { w.workflows++ }

func TestRegistrationAndOnboarding(t *testing.T) {
	cfg, e := modules.ParseModuleInput(ModuleName, json.RawMessage(`{"token":"{env:AKAMAI_API_TOKEN}"}`))
	if e != nil {
		t.Fatal(e)
	}
	c := cfg.(*ModuleConfig)
	if c.BaseURL != defaultBaseURL || c.RequestTimeout != "30s" {
		t.Fatalf("defaults: %+v", c)
	}
	desc, ok := modules.GetModuleConfigDescriptor(ModuleName)
	if !ok {
		t.Fatal("onboarding form missing")
	}
	paths := map[string]bool{}
	for _, group := range desc.FieldGroups {
		for _, row := range group.Rows {
			for _, field := range row.Fields {
				paths[field.JSONPath] = true
			}
		}
	}
	for _, name := range []string{"base_url", "token", "request_timeout", "capacity_base_url", "capacity_token"} {
		if !paths[name] {
			t.Errorf("form is missing %s", name)
		}
	}
	if len(paths) != 5 || len(modules.ModuleDependencies(ModuleName)) != 0 {
		t.Fatal("unexpected configuration fields or stack dependency")
	}
	reg, ok := modules.LookupConstruct(ModuleName)
	if !ok {
		t.Fatal("constructor missing")
	}
	if reg.AutoLoad {
		t.Fatal("provider module should only load when configured")
	}
	w := &recordingWorker{Worker: worker.NewMockWorker(), activities: make(map[string]any)}
	if _, e = reg.Construct(&ModuleConfig{Token: "read-only-token"}, nil, modules.Infra{}, w); e != nil {
		t.Fatal(e)
	}
	if len(w.activities) != 3 || w.workflows != 0 {
		t.Fatalf("construction registered unexpected pollers: activities=%d workflows=%d", len(w.activities), w.workflows)
	}
	if _, e = NewModule(nil, w); e == nil {
		t.Fatal("nil config accepted")
	}
}

func TestConfig(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config ModuleConfig
		valid  bool
	}{
		{"defaults", ModuleConfig{Token: "token"}, true},
		{"test endpoint", ModuleConfig{Token: "token", BaseURL: "http://127.0.0.1:1234/v4"}, true},
		{"HTTPS endpoint", ModuleConfig{Token: "token", BaseURL: "https://api.example.com/v4"}, true},
		{"external plaintext", ModuleConfig{Token: "token", BaseURL: "http://api.example.com/v4"}, false},
		{"endpoint credentials", ModuleConfig{Token: "token", BaseURL: "https://user:password@api.example.com/v4"}, false},
		{"endpoint query", ModuleConfig{Token: "token", BaseURL: "https://api.example.com/v4?q=1"}, false},
		{"endpoint fragment", ModuleConfig{Token: "token", BaseURL: "https://api.example.com/v4#fragment"}, false},
		{"relative endpoint", ModuleConfig{Token: "token", BaseURL: "/v4"}, false},
		{"missing token", ModuleConfig{}, false},
		{"negative timeout", ModuleConfig{Token: "token", RequestTimeout: "-1s"}, false},
		{"fast boundary", ModuleConfig{Token: "token", RequestTimeout: "1m"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if e := tc.config.Validate(); (e == nil) != tc.valid {
				t.Fatalf("Validate() = %v", e)
			}
		})
	}
}

func TestEndpointOnboarding(t *testing.T) {
	cfg, err := modules.ParseModuleInput(ModuleName, json.RawMessage(`{"token":"test","base_url":"https://api.example.com/v4/"}`))
	if err != nil {
		t.Fatal(err)
	}
	if c := cfg.(*ModuleConfig); c.BaseURL != "https://api.example.com/v4" {
		t.Fatalf("endpoint not normalized: %q", c.BaseURL)
	}
	desc, _ := modules.GetModuleConfigDescriptor(ModuleName)
	for _, group := range desc.FieldGroups {
		for _, row := range group.Rows {
			for _, field := range row.Fields {
				if field.JSONPath == "base_url" && field.Placeholder != defaultBaseURL {
					t.Fatalf("endpoint placeholder differs from runtime default")
				}
			}
		}
	}
}
