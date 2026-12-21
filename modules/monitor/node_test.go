// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestGetNode(t *testing.T) {
	ctx := context.Background()

	pool := dbtest.NewMaestroTestDB(t)
	hm, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), slogt.New(t))
	if err != nil {
		t.Fatalf("couldn't initialize test history module: %v", err)
	}

	baseTime := time.Now()
	err = hm.BatchInsert(ctx, []*history.NodeHistory{
		{
			Hostname:   "test-node",
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"reason": "unable to create sensor cache file"},
		},
		{
			Hostname:   "test-node",
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			EventType:  history.DIAGNOSED,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"component": "nvswitch"},
		},
		{
			Hostname:   "test-node",
			CreatedAt:  baseTime.Add(5 * time.Hour),
			OccurredAt: baseTime.Add(5 * time.Hour),
			EventType:  history.ASSIGNED_TO_ENGINEER,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"reason": "failure to upload logs"},
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	tests := []struct {
		name    string
		nodeID  string
		wantErr bool
		check   func(*testing.T, *Node)
	}{
		{
			name:   "get node info",
			nodeID: "test-node",
			check: func(t *testing.T, node *Node) {
				if node.NodeID != "test-node" {
					t.Errorf("expected node ID test-node, got %s", node.NodeID)
				}
				if node.BreakfixState != history.ASSIGNED_TO_ENGINEER {
					t.Errorf("expected breakfix state ASSIGNED_TO_ENGINEER, got %s", node.BreakfixState)
				}
				if node.Hostname != "test-node" {
					t.Errorf("expected hostname test-node, got %s", node.Hostname)
				}
				if len(node.History.Events) != 3 {
					t.Errorf("expected 3 history entries, got %d", len(node.History.Events))
				}
			},
		},
		{
			name:   "different node ID",
			nodeID: "other-node",
			check: func(t *testing.T, node *Node) {
				if node.NodeID != "other-node" {
					t.Errorf("expected node ID other-node, got %s", node.NodeID)
				}
				if node.Hostname != "other-node" {
					t.Errorf("expected hostname other-node, got %s", node.Hostname)
				}
				if len(node.History.Events) != 0 {
					t.Errorf("expected 0 history entries, got %d", len(node.History.Events))
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create a minimal Module for testing
			m := &Module{history: hm}
			node, err := m.getNode(ctx, tt.nodeID)
			if (err != nil) != tt.wantErr {
				t.Fatalf("getNode() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if tt.check != nil {
				tt.check(t, node)
			}
		})
	}
}

func TestNodeTemplateDataFreshnessBadge(t *testing.T) {
	templateData, err := templateFS.ReadFile("templates/node.html")
	if err != nil {
		t.Fatal(err)
	}

	markup := string(templateData)
	for _, want := range []string{
		`data-shared-tooltip-id="node-data-freshness-tooltip"`,
		`data-tooltip-content-id="node-data-freshness-tooltip-content-{{.Node.NodeID}}"`,
		`role="button"`,
		`aria-label="Show data freshness details"`,
		`nve-layout="column gap:md align:stretch"`,
		`window.maestro.useSharedTooltip({ id: 'node-data-freshness-tooltip', contentMaxWidth: 'min(480px, 90vw)' })`,
	} {
		if !strings.Contains(markup, want) {
			t.Errorf("node template does not contain %q", want)
		}
	}

	reasonUpdated := strings.Index(markup, `>Reason Updated</dt>`)
	badge := strings.Index(markup, `aria-label="Show data freshness details"`)
	if reasonUpdated < 0 || badge < reasonUpdated {
		t.Fatal("data freshness badge is not after the Reason Updated label")
	}
	if reasonUpdatedEnd := strings.Index(markup[reasonUpdated:], `</dd>`); reasonUpdatedEnd < 0 || badge > reasonUpdated+reasonUpdatedEnd {
		t.Error("data freshness badge is not in the Reason Updated row")
	}
}

func TestGetNodeHistory(t *testing.T) {
	ctx := context.Background()

	t.Helper()
	pool := dbtest.NewMaestroTestDB(t)
	hm, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), slogt.New(t))
	if err != nil {
		t.Fatalf("couldn't initialize test history module: %v", err)
	}

	baseTime := time.Now()
	err = hm.BatchInsert(ctx, []*history.NodeHistory{
		{
			Hostname:   "node-001",
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"reason": "unable to create sensor cache file"},
		},
		{
			Hostname:   "node-001",
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			EventType:  history.DIAGNOSED,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"component": "nvswitch"},
		},
		{
			Hostname:   "node-001",
			CreatedAt:  baseTime.Add(2 * time.Hour),
			OccurredAt: baseTime.Add(2 * time.Hour),
			EventType:  history.EXITED_BREAKFIX,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"hostname": "node-001"},
		},
		{
			Hostname:   "node-001",
			CreatedAt:  baseTime.Add(5 * time.Hour),
			OccurredAt: baseTime.Add(5 * time.Hour),
			EventType:  history.ENTERED_BREAKFIX,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"reason": "ib_interface_error"},
		},
		{
			Hostname:   "node-001",
			CreatedAt:  baseTime.Add(5*time.Hour + 10*time.Minute),
			OccurredAt: baseTime.Add(5*time.Hour + 10*time.Minute),
			EventType:  history.ASSIGNED_TO_ENGINEER,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"reason": "failure to upload logs"},
		},
		// node-002
		{
			Hostname:   "node-002",
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "reboot issued : reboot timed out"},
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	tests := []struct {
		name    string
		nodeID  string
		wantErr bool
		check   func(*testing.T, []NodeHistoryEntry)
	}{
		{
			name:   "get node history",
			nodeID: "node-001",
			check: func(t *testing.T, events []NodeHistoryEntry) {
				if len(events) != 5 {
					t.Errorf("expected 5 history entries, got %d", len(events))
				}
				// Check first entry
				if events[0].EventType != string(history.ASSIGNED_TO_ENGINEER) {
					t.Errorf("expected first event %s, got %s", history.ASSIGNED_TO_ENGINEER, events[0].EventType)
				}
				if events[0].Details != "failure to upload logs" {
					t.Errorf("expected first details 'failure to upload logs', got %s", events[0].Details)
				}
			},
		},
		{
			name:   "get node history",
			nodeID: "node-002",
			check: func(t *testing.T, events []NodeHistoryEntry) {
				if len(events) != 1 {
					t.Errorf("expected 1 history entries, got %d", len(events))
				}
				// Check first entry
				if events[0].EventType != string(history.ENTERED_BREAKFIX) {
					t.Errorf("expected first event %s, got %s", history.ASSIGNED_TO_ENGINEER, events[0].EventType)
				}
				if events[0].Details != "reboot issued : reboot timed out" {
					t.Errorf("expected first details 'reboot issued : reboot timed out', got %s", events[0].Details)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Module{history: hm}
			node, err := m.getNodeHistory(ctx, tt.nodeID)
			historyEvents := node.History.Events
			if (err != nil) != tt.wantErr {
				t.Errorf("getNodeHistory() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && tt.check != nil {
				tt.check(t, historyEvents)
			}
		})
	}
}

func TestParseNodeIssues(t *testing.T) {
	jiraBase := "https://jira.example.com/browse/"
	providerBase := "https://provider.example.com/tickets/"
	tests := []struct {
		name   string
		events []NodeHistoryEntry
		want   []NodeJiraIssue
	}{
		{
			name: "OPS- issue",
			events: []NodeHistoryEntry{{
				IssueKey: "OPS-123",
				Status:   "Open",
			}},
			want: []NodeJiraIssue{{
				IssueKey: "OPS-123",
				Status:   "Open",
				URL:      jiraBase + "OPS-123",
			}},
		},
		{
			name: "PLATFORM- issue",
			events: []NodeHistoryEntry{{
				IssueKey: "PLATFORM-456",
				Status:   "In Progress",
			}},
			want: []NodeJiraIssue{{
				IssueKey: "PLATFORM-456",
				Status:   "In Progress",
				URL:      jiraBase + "PLATFORM-456",
			}},
		},
		{
			name: "other prefix",
			events: []NodeHistoryEntry{{
				IssueKey: "FOO-999",
				Resolved: "maybe",
			}},
			want: []NodeJiraIssue{{
				IssueKey: "FOO-999",
				Status:   "Resolved: maybe",
				URL:      "",
			}},
		},
		{
			name: "numeric provider issue",
			events: []NodeHistoryEntry{{
				IssueKey: "123456",
				Status:   "Open",
			}},
			want: []NodeJiraIssue{{
				IssueKey: "123456",
				Status:   "Open",
				URL:      providerBase + "123456",
			}},
		},
		{
			name: "UUID provider issue",
			events: []NodeHistoryEntry{{
				IssueKey: "123e4567-e89b-12d3-a456-426614174000",
				Status:   "Open",
			}},
			want: []NodeJiraIssue{{
				IssueKey: "123e4567-e89b-12d3-a456-426614174000",
				Status:   "Open",
				URL:      providerBase + "123e4567-e89b-12d3-a456-426614174000",
			}},
		},
		{
			name: "prefixed provider issue",
			events: []NodeHistoryEntry{{
				IssueKey: "VENDOR-789",
				Status:   "Open",
			}},
			want: []NodeJiraIssue{{
				IssueKey: "VENDOR-789",
				Status:   "Open",
				URL:      providerBase + "VENDOR-789",
			}},
		},
		{
			name: "empty IssueKey",
			events: []NodeHistoryEntry{{
				IssueKey: "",
			}},
			want: []NodeJiraIssue{},
		},
	}

	m := &Module{ticketPrefixURLMap: map[string]ticketSettings{
		"":         {BaseURL: providerBase, IsProvider: true},
		"OPS":      {BaseURL: jiraBase, Prefix: "OPS"},
		"PLATFORM": {BaseURL: jiraBase, Prefix: "PLATFORM"},
		"VENDOR-":  {BaseURL: providerBase, Prefix: "VENDOR-", IsProvider: true},
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := m.parseNodeIssues(tt.events)
			if err != nil {
				t.Fatalf("parseNodeIssues() error = %v", err)
			}
			if len(got) != len(tt.want) {
				t.Errorf("expected %d issues, got %d", len(tt.want), len(got))
				return
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("issue[%d] = %+v, want %+v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestResolveSerialToHostname(t *testing.T) {
	ctx := context.Background()

	pool := dbtest.NewMaestroTestDB(t)
	hm, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), slogt.New(t))
	if err != nil {
		t.Fatalf("couldn't initialize test history module: %v", err)
	}

	baseTime := time.Now()
	err = hm.BatchInsert(ctx, []*history.NodeHistory{
		{
			Hostname:   "node-with-serial",
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			WorkflowID: "wf-1",
			Tags:       map[string]string{"serial": "SN-ABC123"},
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	m := &Module{history: hm}

	t.Run("found", func(t *testing.T) {
		hostname, err := m.resolveSerialToHostname(ctx, "SN-ABC123")
		if err != nil {
			t.Fatalf("resolveSerialToHostname() unexpected error: %v", err)
		}
		if hostname != "node-with-serial" {
			t.Errorf("expected hostname 'node-with-serial', got %q", hostname)
		}
	})

	t.Run("not found", func(t *testing.T) {
		_, err := m.resolveSerialToHostname(ctx, "SN-NONEXISTENT")
		if err == nil {
			t.Fatal("resolveSerialToHostname() expected error, got nil")
		}
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("expected ErrNotFound, got %v", err)
		}
	})
}

func TestNodeHistoryTableProvider_SortsSameTimestampByEventID(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)
	hm, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), slogt.New(t))
	if err != nil {
		t.Fatalf("couldn't initialize test history module: %v", err)
	}

	const nodeID = "test-node"
	occurredAt := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	_, err = pool.Exec(ctx, `
		INSERT INTO node_history (id, hostname, workflow_id, occurred_at, tenant_uuid, event_type, tags)
		VALUES
			(51, @hostname, 'test-workflow', @occurred_at, @tenant_uuid, @closure_type, '{"ticket":"OPS-101","status":"CLOSED","resolved":"true"}'),
			(52, @hostname, 'test-workflow', @occurred_at, @tenant_uuid, @exit_type, '{}')
	`, pgx.NamedArgs{
		"hostname":     nodeID,
		"occurred_at":  occurredAt,
		"tenant_uuid":  tenant.DefaultTenantUUID,
		"closure_type": history.ASSIGNED_TO_ENGINEER,
		"exit_type":    history.EXITED_BREAKFIX,
	})
	if err != nil {
		t.Fatalf("failed to seed node history: %v", err)
	}

	provider := &nodeHistoryTableProvider{history: hm, nodeID: nodeID}
	for _, column := range []string{"timestamp", "occurred_at"} {
		for _, tt := range []struct {
			direction htmlutil.SortDirection
			want      [2]string
		}{
			{htmlutil.SortAsc, [2]string{history.ASSIGNED_TO_ENGINEER, history.EXITED_BREAKFIX}},
			{htmlutil.SortDesc, [2]string{history.EXITED_BREAKFIX, history.ASSIGNED_TO_ENGINEER}},
		} {
			t.Run(column+"/"+string(tt.direction), func(t *testing.T) {
				data, err := provider.GetData(t.Context(), htmlutil.TableRequest{
					Page:       1,
					PageSize:   2,
					SortColumn: column,
					SortDir:    tt.direction,
				})
				if err != nil {
					t.Fatalf("GetData() error: %v", err)
				}
				if len(data.Rows) != len(tt.want) {
					t.Fatalf("GetData() returned %d rows, want %d", len(data.Rows), len(tt.want))
				}
				for i, want := range tt.want {
					if got := data.Rows[i].(map[string]any)["event_type"]; got != want {
						t.Errorf("row %d event type = %v, want %s", i, got, want)
					}
				}
			})
		}
	}
}

func TestNodeHistoryTable_CSVExport(t *testing.T) {
	ctx := context.Background()

	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	hm, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), logger)
	if err != nil {
		t.Fatalf("couldn't initialize test history module: %v", err)
	}

	baseTime := time.Now()
	err = hm.BatchInsert(ctx, []*history.NodeHistory{
		{
			Hostname:   "test-node",
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			EventType:  history.ENTERED_BREAKFIX,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"reason": "disk_failure"},
		},
		{
			Hostname:   "test-node",
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			EventType:  history.ASSIGNED_TO_ENGINEER,
			WorkflowID: "test-workflow",
			Tags:       map[string]string{"ticket": "OPS-101", "status": "OPEN"},
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	// Create monitor module
	mc := &ModuleConfig{}
	m, err := NewModule(mc, "test-datacenter", hm, nil, nil, "", "", logger)
	if err != nil {
		t.Fatalf("failed to create monitor module: %v", err)
	}

	// Create tenant context
	tc := &tenant.TenantContext{
		Datacenter: "test",
		EnvColor:   "#76b900",
	}

	// Test CSV export endpoint (now handled by monitorNode with format=csv)
	req := httptest.NewRequest(http.MethodGet, "/monitor/node?nodeId=test-node&format=csv", nil)
	req = req.WithContext(tenant.NewContext(ctx, tc))
	rec := httptest.NewRecorder()

	m.monitorNode(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected status %d, got %d: %s", http.StatusOK, rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Errorf("expected CSV Content-Type, got %s", rec.Header().Get("Content-Type"))
	}
}
