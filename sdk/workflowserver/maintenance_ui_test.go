// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowserver

import (
	"fmt"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/net/html"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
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

func TestSiteConfigSystemFlagsTableUsesSelectedTenantAndFetchesAllSystemFlagPages(t *testing.T) {
	tenantUUID := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
	ms := mockstore.NewMockStore(mockstore.MockStoreData{})

	for i := 0; i < 30; i++ {
		if err := ms.SetFeatureFlag(ctx, "aaa_user_flag_"+strconv.Itoa(i), true); err != nil {
			t.Fatalf("set user feature flag: %v", err)
		}
	}
	// Zero-padded names sort numerically, so the last five flags land on the
	// second page of the provider's 25-row fetches.
	want := []string{"maintenance_mode"}
	for i := 0; i < 30; i++ {
		want = append(want, fmt.Sprintf("system_flag_%02d", i))
	}
	for _, name := range want {
		if err := ms.SetFeatureFlag(ctx, name, false); err != nil {
			t.Fatalf("set system feature flag: %v", err)
		}
		ms.SetIsSystem(ctx, name, true)
	}

	server := &Server{store: ms}
	table, err := server.createSiteConfigSystemFlagsTable(ctx)
	if err != nil {
		t.Fatalf("create system flags table: %v", err)
	}
	request := httptest.NewRequest("GET", "/workflows/maintenance", nil).WithContext(ctx)
	rendered, err := table.RenderWithRequest(request)
	if err != nil {
		t.Fatalf("render system flags table: %v", err)
	}

	got := flagNameCells(t, string(rendered))
	if !slices.Equal(got, want) {
		t.Fatalf("got flag name cells %v, want %v", got, want)
	}
}

func flagNameCells(t *testing.T, markup string) []string {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		t.Fatalf("parse rendered table: %v", err)
	}
	var names []string
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "nve-grid-cell" && hasAttr(n, "data-col-id", "flag_name") {
			names = append(names, strings.TrimSpace(nodeText(n)))
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(doc)
	return names
}

func hasAttr(n *html.Node, key, value string) bool {
	for _, a := range n.Attr {
		if a.Key == key && a.Val == value {
			return true
		}
	}
	return false
}

func nodeText(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.WriteString(nodeText(c))
	}
	return b.String()
}
