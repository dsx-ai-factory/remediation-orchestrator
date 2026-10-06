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
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

func enabledWorkflow() workflowWithStatus {
	return workflowWithStatus{
		Workflow:  &store.Workflow{ScriptName: "breakfix.star", WorkflowName: "triage"},
		IsEnabled: true,
	}
}

func TestFormatStatusWithActions_Admin(t *testing.T) {
	ws := enabledWorkflow()

	withAdmin := string(formatStatusWithActions(workflowCaps{canAdmin: true})(ws))
	if !strings.Contains(withAdmin, `data-action="disable"`) {
		t.Errorf("admin user should get an active disable button, got: %s", withAdmin)
	}
	if strings.Contains(withAdmin, "disabled") {
		t.Errorf("admin user button should not be disabled, got: %s", withAdmin)
	}

	withoutAdmin := string(formatStatusWithActions(workflowCaps{canAdmin: false})(ws))
	if strings.Contains(withoutAdmin, "data-action") {
		t.Errorf("non-admin user should not see action buttons, got: %s", withoutAdmin)
	}
	if strings.Contains(withoutAdmin, "nve-icon-button") {
		t.Errorf("non-admin user should not see action buttons, got: %s", withoutAdmin)
	}
	if !strings.Contains(withoutAdmin, "Enabled") {
		t.Errorf("non-admin user should still see status badge, got: %s", withoutAdmin)
	}
	if !strings.Contains(withoutAdmin, `<nve-badge status="success">Enabled</nve-badge>`) {
		t.Errorf("non-admin user should see status badge without action buttons, got: %s", withoutAdmin)
	}
}

func TestFormatStatusWithActions_MaintenanceDisabledWorkflow(t *testing.T) {
	now := time.Now()
	ws := workflowWithStatus{
		Workflow: &store.Workflow{
			ScriptName:            "breakfix.star",
			WorkflowName:          "triage",
			MaintenanceDisabledAt: &now,
		},
		IsEnabled: false,
	}

	html := string(formatStatusWithActions(workflowCaps{canAdmin: true})(ws))

	if strings.Contains(html, `data-action="enable"`) {
		t.Errorf("maintenance-paused workflow should not have an active enable button, got: %s", html)
	}
	if !strings.Contains(html, "disabled") {
		t.Errorf("enable button should be disabled during maintenance pause, got: %s", html)
	}
	if !strings.Contains(html, "Cannot enable while paused for maintenance") {
		t.Errorf("disabled enable button should explain why, got: %s", html)
	}
}

func TestFormatCircuitBreakerActions_Admin(t *testing.T) {
	ws := enabledWorkflow()

	withAdmin := string(formatCircuitBreakerActions(workflowCaps{canAdmin: true})(ws))
	if !strings.Contains(withAdmin, `data-action="breaker-config"`) {
		t.Errorf("admin user should get an active add-breaker button, got: %s", withAdmin)
	}

	withoutAdmin := string(formatCircuitBreakerActions(workflowCaps{canAdmin: false})(ws))
	if strings.Contains(withoutAdmin, "data-action") {
		t.Errorf("non-admin user should not see circuit breaker buttons, got: %s", withoutAdmin)
	}
	if !strings.Contains(withoutAdmin, "—") {
		t.Errorf("non-admin user should see placeholder when actions are unavailable, got: %s", withoutAdmin)
	}
}

func TestFormatPauseOnMaintenance(t *testing.T) {
	ws := enabledWorkflow()

	withAdmin := string(formatPauseOnMaintenance(workflowCaps{canAdmin: true}, false)(ws))
	if strings.Contains(withAdmin, " disabled") {
		t.Errorf("admin user toggle should not be disabled, got: %s", withAdmin)
	}
	if !strings.Contains(withAdmin, "data-pause-on-maintenance") {
		t.Errorf("admin user should see pause-on-maintenance toggle, got: %s", withAdmin)
	}

	withoutAdmin := string(formatPauseOnMaintenance(workflowCaps{canAdmin: false}, false)(ws))
	if strings.Contains(withoutAdmin, "nve-switch") {
		t.Errorf("non-admin user should not see a switch, got: %s", withoutAdmin)
	}
	if !strings.Contains(withoutAdmin, `<nve-badge>Off</nve-badge>`) {
		t.Errorf("non-admin user should see Off badge when pause-on-maintenance is false, got: %s", withoutAdmin)
	}

	wsChecked := enabledWorkflow()
	wsChecked.Workflow.PauseOnMaintenance = true
	withoutAdminOn := string(formatPauseOnMaintenance(workflowCaps{canAdmin: false}, false)(wsChecked))
	if !strings.Contains(withoutAdminOn, `<nve-badge status="success">On</nve-badge>`) {
		t.Errorf("non-admin user should see On badge when pause-on-maintenance is true, got: %s", withoutAdminOn)
	}

	checkedHTML := string(formatPauseOnMaintenance(workflowCaps{canAdmin: true}, false)(wsChecked))
	if !strings.Contains(checkedHTML, " checked") {
		t.Errorf("toggle should be checked when PauseOnMaintenance is true, got: %s", checkedHTML)
	}

	uncheckedHTML := string(formatPauseOnMaintenance(workflowCaps{canAdmin: true}, false)(ws))
	if strings.Contains(uncheckedHTML, " checked") {
		t.Errorf("toggle should not be checked when PauseOnMaintenance is false, got: %s", uncheckedHTML)
	}
}

func TestFormatPauseOnMaintenance_GrayedOutDuringMaintenance(t *testing.T) {
	ws := enabledWorkflow()

	html := string(formatPauseOnMaintenance(workflowCaps{canAdmin: true}, true)(ws))
	if !strings.Contains(html, "disabled") {
		t.Errorf("toggle should be disabled during active maintenance, got: %s", html)
	}
	if !strings.Contains(html, "Cannot change while maintenance pause is active") {
		t.Errorf("toggle should explain why it's disabled, got: %s", html)
	}
}

func TestFormatRunAction_Operate(t *testing.T) {
	ws := enabledWorkflow()

	withOperate := string(formatRunAction(workflowCaps{canOperate: true})(ws))
	if !strings.Contains(withOperate, `data-action="run"`) {
		t.Errorf("operator should get an active run button, got: %s", withOperate)
	}
	if strings.Contains(withOperate, "disabled") {
		t.Errorf("operator run button should not be disabled, got: %s", withOperate)
	}

	withoutOperate := string(formatRunAction(workflowCaps{canOperate: false})(ws))
	if strings.Contains(withoutOperate, "data-action") {
		t.Errorf("non-operator should not see run button, got: %s", withoutOperate)
	}
	if !strings.Contains(withoutOperate, "—") {
		t.Errorf("non-operator should see placeholder when run is unavailable, got: %s", withoutOperate)
	}
}
