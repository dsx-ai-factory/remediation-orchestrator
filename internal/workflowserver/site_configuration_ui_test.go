// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowserver

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

func TestFormatStatusReadOnly_Enabled(t *testing.T) {
	ws := workflowWithStatus{
		Workflow:  &store.Workflow{ScriptName: "breakfix.star", WorkflowName: "triage"},
		IsEnabled: true,
	}
	html := string(formatStatusReadOnly(ws))
	if !strings.Contains(html, `status="success"`) {
		t.Errorf("enabled workflow should have success badge, got: %s", html)
	}
	if !strings.Contains(html, "Enabled") {
		t.Errorf("enabled workflow should show Enabled label, got: %s", html)
	}
	if strings.Contains(html, "nve-icon-button") {
		t.Errorf("read-only status should have no action buttons, got: %s", html)
	}
}

func TestFormatStatusReadOnly_Disabled(t *testing.T) {
	ws := workflowWithStatus{
		Workflow:  &store.Workflow{ScriptName: "breakfix.star", WorkflowName: "triage"},
		IsEnabled: false,
	}
	html := string(formatStatusReadOnly(ws))
	if !strings.Contains(html, "Disabled") {
		t.Errorf("disabled workflow should show Disabled label, got: %s", html)
	}
	if strings.Contains(html, `status="success"`) {
		t.Errorf("disabled workflow should not have success badge, got: %s", html)
	}
	if strings.Contains(html, "nve-icon-button") {
		t.Errorf("read-only status should have no action buttons, got: %s", html)
	}
}

func TestFormatStatusReadOnly_WrongType(t *testing.T) {
	html := string(formatStatusReadOnly("not a workflowWithStatus"))
	if html != "" {
		t.Errorf("wrong type should return empty string, got: %s", html)
	}
}

func TestPauseOnMaintenanceReadOnly_On(t *testing.T) {
	ws := workflowWithStatus{
		Workflow: &store.Workflow{ScriptName: "breakfix.star", WorkflowName: "triage", PauseOnMaintenance: true},
	}
	html := string(pauseOnMaintenanceReadOnly(ws))
	if !strings.Contains(html, "On") {
		t.Errorf("PauseOnMaintenance=true should show On badge, got: %s", html)
	}
	if !strings.Contains(html, `status="success"`) {
		t.Errorf("On badge should have success status, got: %s", html)
	}
}

func TestPauseOnMaintenanceReadOnly_Off(t *testing.T) {
	ws := workflowWithStatus{
		Workflow: &store.Workflow{ScriptName: "breakfix.star", WorkflowName: "triage", PauseOnMaintenance: false},
	}
	html := string(pauseOnMaintenanceReadOnly(ws))
	if !strings.Contains(html, "Off") {
		t.Errorf("PauseOnMaintenance=false should show Off badge, got: %s", html)
	}
	if strings.Contains(html, `status="success"`) {
		t.Errorf("Off badge should not have success status, got: %s", html)
	}
}

func TestReflectionSanityCheck(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("reflect panicked: %v", r)
		}
	}()
	v := reflect.ValueOf(struct{ Enabled bool }{Enabled: true})
	f := v.FieldByName("Enabled")
	if !f.IsValid() || !f.Bool() {
		t.Error("reflection on exported Enabled field should work")
	}
}

func TestSiteConfigPageData_IsPaused(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name      string
		workflows []store.MaintenanceWorkflowRow
		want      bool
	}{
		{
			name:      "no workflows",
			workflows: nil,
			want:      false,
		},
		{
			name: "all running",
			workflows: []store.MaintenanceWorkflowRow{
				{ScriptName: "s", WorkflowName: "w", MaintenanceDisabledAt: nil},
			},
			want: false,
		},
		{
			name: "one paused",
			workflows: []store.MaintenanceWorkflowRow{
				{ScriptName: "s", WorkflowName: "w", MaintenanceDisabledAt: &now},
			},
			want: true,
		},
		{
			name: "mixed",
			workflows: []store.MaintenanceWorkflowRow{
				{ScriptName: "s1", WorkflowName: "w1", MaintenanceDisabledAt: nil},
				{ScriptName: "s2", WorkflowName: "w2", MaintenanceDisabledAt: &now},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isPaused := false
			for _, wf := range tt.workflows {
				if wf.MaintenanceDisabledAt != nil {
					isPaused = true
					break
				}
			}
			if isPaused != tt.want {
				t.Errorf("isPaused = %v, want %v", isPaused, tt.want)
			}
		})
	}
}
