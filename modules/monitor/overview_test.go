// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"bytes"
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestNodeEventTableProvider_GetData(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)

	historyModule, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), slogt.New(t))
	if err != nil {
		t.Fatalf("failed to create history module: %v", err)
	}

	// Insert test data in validation
	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	err = historyModule.BatchInsert(ctx, []*history.NodeHistory{
		// node-001 assigned to engineer with open ticket
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			Hostname:   "node-001",
			WorkflowID: "workflow-002",
			EventType:  history.DIAGNOSED,
			Tags:       map[string]string{"reason": "disk_failure"},
		},
		{
			CreatedAt:  baseTime.Add(2 * time.Hour),
			OccurredAt: baseTime.Add(2 * time.Hour),
			Hostname:   "node-001",
			WorkflowID: "workflow-003",
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"reason": "starting_repair", "ticket": "OPS-101", "status": "OPEN"},
		},
		// node-002 assigned to operator
		{
			CreatedAt:  baseTime.Add(3 * time.Hour),
			OccurredAt: baseTime.Add(3 * time.Hour),
			Hostname:   "node-002",
			WorkflowID: "workflow-004",
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "initial_state"},
		},
		{
			CreatedAt:  baseTime.Add(4 * time.Hour),
			OccurredAt: baseTime.Add(4 * time.Hour),
			Hostname:   "node-002",
			WorkflowID: "workflow-005",
			EventType:  history.DIAGNOSED,
			Tags:       map[string]string{"reason": "network_failure"},
		},
		{
			CreatedAt:  baseTime.Add(5 * time.Hour),
			OccurredAt: baseTime.Add(5 * time.Hour),
			Hostname:   "node-002",
			WorkflowID: "workflow-006",
			EventType:  history.ASSIGNED_TO_OPERATOR,
			Tags:       map[string]string{"reason": "network_failure", "ticket": "PLATFORM-008", "status": "OPEN"},
		},
		// node-003 returned to production
		{
			CreatedAt:  baseTime.Add(4 * time.Hour),
			OccurredAt: baseTime.Add(4 * time.Hour),
			Hostname:   "node-003",
			WorkflowID: "workflow-007",
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "failed_autoremediation", "ticket": "OPS-102", "status": "OPEN"},
		},
		{
			CreatedAt:  baseTime.Add(5 * time.Hour),
			OccurredAt: baseTime.Add(5 * time.Hour),
			Hostname:   "node-003",
			WorkflowID: "workflow-007",
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"reason": "failed_autoremediation", "ticket": "OPS-102", "status": "OPEN"},
		},
		{
			CreatedAt:  baseTime.Add(6 * time.Hour),
			OccurredAt: baseTime.Add(6 * time.Hour),
			Hostname:   "node-003",
			WorkflowID: "workflow-008",
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"reason": "failed_autoremediation", "ticket": "OPS-102", "status": "CLOSED"},
		},
		{
			CreatedAt:  baseTime.Add(6*time.Hour + 1*time.Minute),
			OccurredAt: baseTime.Add(6*time.Hour + 1*time.Minute),
			Hostname:   "node-003",
			WorkflowID: "workflow-009",
			EventType:  history.EXITED_BREAKFIX,
			Tags:       map[string]string{"hostname": "node-003"},
		},
		// node-004 SEEN event is ignored
		{
			CreatedAt:  baseTime.Add(2 * time.Hour),
			OccurredAt: baseTime.Add(2 * time.Hour),
			Hostname:   "node-004",
			WorkflowID: "workflow-010",
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "failed_autoremediation", "ticket": "OPS-102", "status": "OPEN"},
		},
		{
			CreatedAt:  baseTime.Add(3 * time.Hour),
			OccurredAt: baseTime.Add(3 * time.Hour),
			Hostname:   "node-004",
			WorkflowID: "workflow-013",
			EventType:  history.EXITED_BREAKFIX,
			Tags:       map[string]string{"hostname": "node-004"},
		},
		{
			CreatedAt:  baseTime.Add(4 * time.Hour),
			OccurredAt: baseTime.Add(4 * time.Hour),
			Hostname:   "node-004",
			WorkflowID: "workflow-014",
			EventType:  history.SEEN,
			Tags:       map[string]string{"hostname": "node-004"},
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	// Create the provider
	provider := &nodeEventTableProvider{history: historyModule}

	// Test cases
	tests := []struct {
		name           string
		request        htmlutil.TableRequest
		wantTotalItems int
		wantRowCount   int
		validateRows   func(t *testing.T, rows []any) // Function to validate the returned rows
	}{
		{
			name: "default nodes requiring attention",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 25,
			},
			wantTotalItems: 2, // 2 nodes assinged to human (engineer + operator)
			wantRowCount:   2, // all nodes should return
			validateRows: func(t *testing.T, rows []any) {
				// Rows should be default sorted by ocurrent_at DESC, so node-002 row should be the first
				firstRow := rows[0].(map[string]any)
				if hostname, ok := firstRow["hostname"].(string); !ok || hostname != "node-002" {
					t.Errorf("Expected first row to be node-002, got %v", firstRow["hostname"])
				}
			},
		},
		{
			name: "filter by hostname",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"hostname": "node-001"},
			},
			wantTotalItems: 1, // We have 1 entry per node
			wantRowCount:   1,
			validateRows: func(t *testing.T, rows []any) {
				for i, row := range rows {
					rowMap := row.(map[string]any)
					if hostname, ok := rowMap["hostname"].(string); !ok || hostname != "node-001" {
						t.Errorf("Row %d: Expected hostname to be node-001, got %v", i, hostname)
					}
				}
			},
		},
		{
			name: "filter with no matches",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"hostname": "missing-node"},
			},
			wantTotalItems: 0,
			wantRowCount:   0,
		},
		{
			name: "filter by event_type",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 10,
				Filters:  map[string]string{"event_type": history.ASSIGNED_TO_ENGINEER},
			},
			wantTotalItems: 1, // We have 1 node assigned to engineer
			wantRowCount:   1,
			validateRows: func(t *testing.T, rows []any) {
				for i, row := range rows {
					rowMap := row.(map[string]any)
					if eventType, ok := rowMap["event_type"].(string); !ok || eventType != history.ASSIGNED_TO_ENGINEER {
						t.Errorf("Row %d: Expected event_type to be HEALTHY, got %v", i, eventType)
					}
				}
			},
		},
		{
			name: "pagination - first page",
			request: htmlutil.TableRequest{
				Page:     1,
				PageSize: 1,
			},
			wantTotalItems: 2, // Total 2 nodes returned
			wantRowCount:   1, // But we only get 1 per page
			validateRows: func(t *testing.T, rows []any) {
				// Verify we have the most recent entries
				expectedHostnames := []string{"node-002"}
				for i, expected := range expectedHostnames {
					rowMap := rows[i].(map[string]any)
					if hostname, ok := rowMap["hostname"].(string); !ok || hostname != expected {
						t.Errorf("Row %d: Expected hostname to be %s, got %v", i, expected, hostname)
					}
				}
			},
		},
		{
			name: "pagination - second page",
			request: htmlutil.TableRequest{
				Page:     2,
				PageSize: 1,
			},
			wantTotalItems: 2,
			wantRowCount:   1,
			validateRows: func(t *testing.T, rows []any) {
				// Verify we have one node in second page
				expectedHostnames := []string{"node-001"}
				for i, expected := range expectedHostnames {
					rowMap := rows[i].(map[string]any)
					if hostname, ok := rowMap["hostname"].(string); !ok || hostname != expected {
						t.Errorf("Row %d: Expected hostname to be %s, got %v", i, expected, hostname)
					}
				}
			},
		},
		{
			name: "sort by hostname ASC",
			request: htmlutil.TableRequest{
				Page:       1,
				PageSize:   10,
				SortColumn: "hostname",
				SortDir:    htmlutil.SortAsc,
			},
			wantTotalItems: 2,
			wantRowCount:   2,
			validateRows: func(t *testing.T, rows []any) {
				// First row should be node-001
				firstRow := rows[0].(map[string]any)
				if hostname, ok := firstRow["hostname"].(string); !ok || hostname != "node-001" {
					t.Errorf("Expected first row to be node-001, got %v", firstRow["hostname"])
				}
				if eventType, ok := firstRow["event_type"].(string); !ok || eventType != history.ASSIGNED_TO_ENGINEER {
					t.Errorf("Expected first row state to be ENTERED_BREAKFIX, got %v", eventType)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := provider.GetData(ctx, tt.request)
			if err != nil {
				t.Fatalf("GetData() error = %v", err)
			}

			if result.TotalItems != tt.wantTotalItems {
				t.Errorf("GetData() TotalItems = %v, want %v", result.TotalItems, tt.wantTotalItems)
			}

			if len(result.Rows) != tt.wantRowCount {
				t.Errorf("GetData() returned %d rows, want %d", len(result.Rows), tt.wantRowCount)
			}

			if tt.validateRows != nil {
				tt.validateRows(t, result.Rows)
			}
		})
	}
}

func TestOverviewTicketStatusRendering(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status string
		want   string
	}{
		{
			name:   "open ticket",
			status: "OPEN",
			want:   `<maestro-ticket-status-tag status="OPEN" ticket-id="OPS-101"></maestro-ticket-status-tag>`,
		},
		{name: "missing status"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := brokenNodeToRow(&history.BrokenNodeRow{
				Tags: map[string]string{"ticket": "OPS-101", "status": tt.status},
			})
			if got := string(ticketStatusFormatter(row["ticket_status"])); got != tt.want {
				t.Errorf("ticket status HTML = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTicketColumnsFollowIntegrationConfiguration(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	historyModule, err := history.NewModule(&history.ModuleConfig{}, "", pool, worker.NewMockWorker(), slogt.New(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name        string
		config      ModuleConfig
		wantTickets bool
	}{
		{name: "no integration"},
		{name: "URL without projects", config: ModuleConfig{JiraIssueBaseURL: "https://jira.example.com"}},
		{name: "Jira", config: ModuleConfig{JiraIssueProjects: []string{"OPS"}}, wantTickets: true},
		{name: "provider", config: ModuleConfig{ProviderIssuePrefix: "VENDOR"}, wantTickets: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			op := overviewPage{history: historyModule, ticketPrefixURLMap: getTicketPrefixURLMap(&tt.config)}
			req := httptest.NewRequest(http.MethodGet, "/monitor", nil)
			table, err := op.getNodesTable(req)
			if err != nil {
				t.Fatal(err)
			}
			rendered, err := table.RenderWithRequest(req)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"ticket_key", "ticket_status"} {
				if got := strings.Contains(string(rendered), `data-col-id="`+id+`"`); got != tt.wantTickets {
					t.Errorf("column %s present = %t, want %t", id, got, tt.wantTickets)
				}
			}
			if !strings.Contains(string(rendered), `data-col-id="entered_breakfix_reason"`) {
				t.Error("missing flexible Breakfix Reason column")
			}
		})
	}
}

func TestDocumentLinks(t *testing.T) {
	op := &overviewPage{
		ticketPrefixURLMap: map[string]ticketSettings{
			"ZETA":   {BaseURL: "https://jira.example.com/browse/", Prefix: "ZETA"},
			"OPS":    {BaseURL: "https://jira.example.com/browse/", Prefix: "OPS"},
			"VENDOR": {BaseURL: "https://support.example.com/portal/", Prefix: "VENDOR", IsProvider: true},
		},
	}

	docs := op.getDocumentation()
	if len(docs) != 2 {
		t.Fatalf("len(getDocumentation()) = %d, want 2: %#v", len(docs), docs)
	}
	if docs[0].Title != "OPS Ticket Queue" || docs[1].Title != "ZETA Ticket Queue" {
		t.Errorf("documentation order = %#v, want OPS then ZETA", docs)
	}
	for _, doc := range docs {
		if strings.Contains(doc.Title, "VENDOR") || strings.Contains(doc.URL, "support.example.com") {
			t.Errorf("documentation contains provider queue: %#v", doc)
		}
	}
	if docs[0].URL != "https://jira.example.com//jira/servicedesk/projects/OPS" {
		t.Errorf("configured Jira URL = %q, want existing URL construction", docs[0].URL)
	}
}

func TestGetDashboardLinks(t *testing.T) {
	staticURL := "https://dashboards.example.com/d/static?b=two%20words&a=1+2"
	op := &overviewPage{
		datacenter: "east / &?=+",
		dashboardLinks: []DashboardLinkConfig{
			{Title: "Second", URL: staticURL},
			{Title: "First", URL: "https://dashboards.example.com/d/dynamic?datacenter={datacenter}&view=full"},
		},
	}

	links := op.getDashboardLinks()
	if len(links) != 2 {
		t.Fatalf("len(getDashboardLinks()) = %d, want 2", len(links))
	}
	if links[0].Title != "Second" || links[1].Title != "First" {
		t.Errorf("dashboard order = %#v, want declared order", links)
	}
	if links[0].URL != staticURL {
		t.Errorf("static dashboard URL = %q, want byte-for-byte %q", links[0].URL, staticURL)
	}
	wantDynamicURL := "https://dashboards.example.com/d/dynamic?datacenter=" + url.QueryEscape(op.datacenter) + "&view=full"
	if links[1].URL != wantDynamicURL {
		t.Errorf("dynamic dashboard URL = %q, want %q", links[1].URL, wantDynamicURL)
	}
}

func renderOverviewTemplateForTest(t *testing.T, documentation, dashboardLinks []documentLink) string {
	t.Helper()
	tmpl, err := template.ParseFS(templateFS, "templates/overview.html")
	if err != nil {
		t.Fatalf("template.ParseFS() error = %v", err)
	}
	var rendered bytes.Buffer
	if err := tmpl.ExecuteTemplate(&rendered, "content", map[string]any{
		"Documentation":  documentation,
		"DashboardLinks": dashboardLinks,
		"Table":          template.HTML(""),
	}); err != nil {
		t.Fatalf("ExecuteTemplate() error = %v", err)
	}
	return rendered.String()
}

func TestOverviewDashboardCardRendering(t *testing.T) {
	t.Run("empty documentation and dashboards hide section", func(t *testing.T) {
		rendered := renderOverviewTemplateForTest(t, nil, nil)
		if strings.Contains(rendered, "Documentation & Links") {
			t.Errorf("empty documentation rendered card: %s", rendered)
		}
		if strings.Contains(rendered, "Cluster Health") {
			t.Errorf("empty dashboard configuration rendered card: %s", rendered)
		}
		if strings.Contains(rendered, `<section nve-layout="row gap:md align:wrap">`) {
			t.Errorf("empty link configuration rendered section: %s", rendered)
		}
	})

	t.Run("documentation only hides dashboard card", func(t *testing.T) {
		rendered := renderOverviewTemplateForTest(t, []documentLink{{
			Title: "Operations Guide",
			URL:   "https://docs.example.com/operations",
		}}, nil)
		if !strings.Contains(rendered, "Documentation & Links") {
			t.Errorf("configured documentation card missing: %s", rendered)
		}
		if strings.Contains(rendered, "Cluster Health") {
			t.Errorf("empty dashboard configuration rendered card: %s", rendered)
		}
	})

	t.Run("dashboards only hide documentation card", func(t *testing.T) {
		rendered := renderOverviewTemplateForTest(t, nil, []documentLink{{
			Title: "Node Health",
			URL:   "https://dashboards.example.com/d/health",
		}})
		if strings.Contains(rendered, "Documentation & Links") {
			t.Errorf("empty documentation rendered card: %s", rendered)
		}
		if !strings.Contains(rendered, "Cluster Health") {
			t.Errorf("configured dashboard card missing: %s", rendered)
		}
	})

	t.Run("configured dashboard values are contextually escaped", func(t *testing.T) {
		rendered := renderOverviewTemplateForTest(t, nil, []documentLink{{
			Title: `<script>alert("title")</script>`,
			URL:   "https://dashboards.example.com/d/health?left=1&right=2",
		}})
		if !strings.Contains(rendered, "Cluster Health") {
			t.Errorf("configured dashboard card missing: %s", rendered)
		}
		if strings.Contains(rendered, "<script>") {
			t.Errorf("dashboard title rendered executable markup: %s", rendered)
		}
		if !strings.Contains(rendered, `&lt;script&gt;alert(&#34;title&#34;)&lt;/script&gt;`) {
			t.Errorf("dashboard title was not escaped: %s", rendered)
		}
		if !strings.Contains(rendered, `href="https://dashboards.example.com/d/health?left=1&amp;right=2"`) {
			t.Errorf("dashboard URL was not attribute escaped: %s", rendered)
		}
	})
}

func TestGetCurrentNodeStatus(t *testing.T) {
	baseTime := time.Date(2025, 5, 25, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		events  []*history.NodeHistory
		want    history.NodeHistory
		wantErr bool
	}{
		{
			name:    "no events",
			events:  []*history.NodeHistory{},
			want:    history.NodeHistory{},
			wantErr: true,
		},
		{
			name: "node assigned to engineer",
			events: []*history.NodeHistory{
				{
					Hostname:   "node-001",
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: baseTime,
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(1 * time.Hour),
				},
			},
			want: history.NodeHistory{
				Hostname:   "node-001",
				EventType:  history.ASSIGNED_TO_ENGINEER,
				OccurredAt: baseTime.Add(1 * time.Hour),
			},
		},
		{
			name: "node with closed ticket",
			events: []*history.NodeHistory{
				{
					Hostname:   "node-001",
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: baseTime,
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Tags:       map[string]string{"reason": "disk_failure", "ticket": "VENDOR-001", "status": "OPEN"},
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-101", "status": "OPEN"},
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(3 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-101", "status": "CLOSED"},
				},
			},
			want: history.NodeHistory{
				Hostname:   "node-001",
				EventType:  history.ASSIGNED_TO_PROVIDER,
				OccurredAt: baseTime.Add(1 * time.Hour),
				Tags:       map[string]string{"reason": "disk_failure", "ticket": "VENDOR-001", "status": "OPEN"},
			},
		},
		{
			name: "node assgiend multiple times to engineer",
			events: []*history.NodeHistory{
				{
					Hostname:   "node-001",
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: baseTime,
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Tags:       map[string]string{"reason": "disk_failure", "ticket": "VENDOR-001", "status": "OPEN"},
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-101", "status": "OPEN"},
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(3 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-101", "status": "CLOSED"},
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(4 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-103", "status": "OPEN"},
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(5 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-103", "status": "CLOSED"},
				},
			},
			want: history.NodeHistory{
				Hostname:   "node-001",
				EventType:  history.ASSIGNED_TO_PROVIDER,
				OccurredAt: baseTime.Add(1 * time.Hour),
				Tags:       map[string]string{"reason": "disk_failure", "ticket": "VENDOR-001", "status": "OPEN"},
			},
		},
		{
			name: "No other open ticket",
			events: []*history.NodeHistory{
				{
					Hostname:   "node-001",
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: baseTime,
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-101", "status": "OPEN"},
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-101", "status": "CLOSED"},
				},
			},
			want: history.NodeHistory{
				Hostname:   "node-001",
				EventType:  history.ASSIGNED_TO_ENGINEER,
				OccurredAt: baseTime.Add(2 * time.Hour),
				Tags:       map[string]string{"ticket": "OPS-101", "status": "CLOSED"},
			},
		},
		{
			name: "Node back to validation",
			events: []*history.NodeHistory{
				{
					Hostname:   "node-001",
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: baseTime,
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(1 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-101", "status": "OPEN"},
				},
				{
					Hostname:   "node-001",
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: baseTime.Add(2 * time.Hour),
					Tags:       map[string]string{"ticket": "OPS-101", "status": "CLOSED"},
				},
				{
					Hostname:   "node-001",
					EventType:  history.VALIDATION,
					OccurredAt: baseTime.Add(3 * time.Hour),
				},
			},
			want: history.NodeHistory{
				Hostname:   "node-001",
				EventType:  history.VALIDATION,
				OccurredAt: baseTime.Add(3 * time.Hour),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			statusEvent, err := getCurrentNodeStatus(tt.events)
			if tt.wantErr {
				if err == nil {
					t.Errorf("Expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Errorf("Error getting current node status: %v", err)
			}
			if statusEvent.EventType != tt.want.EventType {
				t.Errorf("Expected status to be %s, got %v", tt.want.EventType, statusEvent.EventType)
			}
			if statusEvent.OccurredAt != tt.want.OccurredAt {
				t.Errorf("Expected occurred_at to be %s, got %v", tt.want.OccurredAt, statusEvent.OccurredAt)
			}
			if tt.want.Tags != nil {
				for k, v := range tt.want.Tags {
					if statusEvent.Tags[k] != v {
						t.Errorf("Expected tag %s to be %s, got %s", k, v, statusEvent.Tags[k])
					}
				}
			}
		})
	}
}

func TestGetCurrentNodeStatusRetainsOwnershipAcrossActivities(t *testing.T) {
	baseTime := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, activity := range []string{history.VALIDATION, history.DIAGNOSED, history.AUTOMATED_REMEDIATION} {
		t.Run(activity, func(t *testing.T) {
			assignment := &history.NodeHistory{
				EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime,
				Tags: map[string]string{"ticket": "TICKET-1", "resolved": "false"},
			}
			events := []*history.NodeHistory{
				assignment,
				{EventType: activity, OccurredAt: baseTime.Add(time.Hour)},
			}
			got, err := getCurrentNodeStatus(events)
			if err != nil {
				t.Fatal(err)
			}
			if got != assignment {
				t.Fatalf("current status = %+v, want unresolved assignment %+v", got, assignment)
			}
		})
	}
}

func TestGetCurrentNodeStatusEqualTimesUseEventID(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	provider := &history.NodeHistory{
		ID: 1, EventType: history.ASSIGNED_TO_PROVIDER, OccurredAt: now.Add(-time.Hour),
		Tags: map[string]string{"ticket": "TICKET-1", "resolved": "false"},
	}
	events := []*history.NodeHistory{
		{ID: 2, EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: now, Tags: map[string]string{"ticket": "TICKET-2", "resolved": "false"}},
		{ID: 3, EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: now, Tags: map[string]string{"ticket": "TICKET-2", "resolved": "true"}},
		provider,
	}
	got, err := getCurrentNodeStatus(events)
	if err != nil {
		t.Fatal(err)
	}
	if got != provider {
		t.Fatalf("current status = %+v, want unresolved provider %+v", got, provider)
	}
}

func TestGetCurrentNodeStatusDoesNotRestorePreviousBreakfixOwner(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, boundary := range []string{history.ENTERED_BREAKFIX, history.EXITED_BREAKFIX} {
		t.Run(boundary, func(t *testing.T) {
			latest := &history.NodeHistory{EventType: history.VALIDATION, OccurredAt: now}
			events := []*history.NodeHistory{
				latest,
				{EventType: boundary, OccurredAt: now.Add(-time.Hour)},
				{EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: now.Add(-2 * time.Hour), Tags: map[string]string{"resolved": "false"}},
			}
			got, err := getCurrentNodeStatus(events)
			if err != nil {
				t.Fatal(err)
			}
			if got != latest {
				t.Fatalf("current status = %+v, want latest activity %+v", got, latest)
			}
		})
	}
}

func TestSortTableRows(t *testing.T) {
	baseTime := time.Date(2025, 5, 28, 12, 29, 0, 0, time.UTC)
	tests := []struct {
		name    string
		events  []*history.NodeHistory
		sortBy  string
		sortDir htmlutil.SortDirection
		want    []*history.NodeHistory
	}{
		{
			name: "Default sort by occurred_at DESC",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime.Add(1 * time.Hour)},
				{Hostname: "node-002", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime.Add(2 * time.Hour)},
				{Hostname: "node-003", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime.Add(3 * time.Hour)},
			},
			want: []*history.NodeHistory{
				{Hostname: "node-003", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-002", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX},
			},
		},
		{
			name: "Sort by occurred_at DESC",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime.Add(1 * time.Hour)},
				{Hostname: "node-002", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime.Add(2 * time.Hour)},
				{Hostname: "node-003", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime.Add(3 * time.Hour)},
			},
			sortBy:  "occurred_at",
			sortDir: htmlutil.SortAsc,
			want: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-002", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-003", EventType: history.ENTERED_BREAKFIX},
			},
		},
		{
			name: "sort by hostname DESC",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime.Add(1 * time.Hour)},
				{Hostname: "node-002", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime.Add(2 * time.Hour)},
				{Hostname: "node-003", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime.Add(3 * time.Hour)},
			},
			sortBy:  "hostname",
			sortDir: htmlutil.SortDesc,
			want: []*history.NodeHistory{
				{Hostname: "node-003", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-002", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sortTableRows(tt.events, tt.sortBy, tt.sortDir)
			if len(got) != len(tt.want) {
				t.Errorf("sortTableRows() length = %v, want %v", len(got), len(tt.want))
				return
			}
			for i := range got {
				if got[i].Hostname != tt.want[i].Hostname {
					t.Errorf("sortTableRows()[%d].Hostname = %v, want %v", i, got[i].Hostname, tt.want[i].Hostname)
				}
			}
		})
	}
}

func TestFilterTableRows(t *testing.T) {
	baseTime := time.Date(2025, 5, 28, 12, 29, 0, 0, time.UTC)
	tests := []struct {
		name    string
		events  []*history.NodeHistory
		filters map[string]string
		want    []*history.NodeHistory
	}{
		{
			name: "no filters",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime},
				{Hostname: "node-002", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime},
			},
			filters: map[string]string{},
			want: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime},
				{Hostname: "node-002", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime},
			},
		},
		{
			name: "filter by hostname",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime},
				{Hostname: "node-002", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime},
			},
			filters: map[string]string{"hostname": "node-001"},
			want: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime},
			},
		},
		{
			name: "filter by event_type",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime},
				{Hostname: "node-002", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime},
			},
			filters: map[string]string{"event_type": history.ASSIGNED_TO_ENGINEER},
			want: []*history.NodeHistory{
				{Hostname: "node-002", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime},
			},
		},
		{
			name: "filter by both hostname and event_type",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime},
				{Hostname: "node-002", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime},
				{Hostname: "node-001", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime},
			},
			filters: map[string]string{
				"hostname":   "node-001",
				"event_type": history.ASSIGNED_TO_ENGINEER,
			},
			want: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime},
			},
		},
		{
			name:    "empty events",
			events:  []*history.NodeHistory{},
			filters: map[string]string{"hostname": "node-001"},
			want:    []*history.NodeHistory{},
		},
		{
			name: "no matching events",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX, OccurredAt: baseTime},
				{Hostname: "node-002", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: baseTime},
			},
			filters: map[string]string{"hostname": "node-003"},
			want:    []*history.NodeHistory{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := filterTableRows(tt.events, tt.filters)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(tt.want) {
				t.Errorf("filterTableRows() length = %v, want %v", len(got), len(tt.want))
				return
			}
			for i := range got {
				if got[i].Hostname != tt.want[i].Hostname {
					t.Errorf("filterTableRows()[%d].Hostname = %v, want %v", i, got[i].Hostname, tt.want[i].Hostname)
				}
				if got[i].EventType != tt.want[i].EventType {
					t.Errorf("filterTableRows()[%d].EventType = %v, want %v", i, got[i].EventType, tt.want[i].EventType)
				}
			}
		})
	}
}

func TestPaginateTableRows(t *testing.T) {
	tests := []struct {
		name     string
		events   []*history.NodeHistory
		page     int
		pageSize int
		want     []*history.NodeHistory
	}{
		{
			name: "first page",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-002", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-003", EventType: history.ENTERED_BREAKFIX},
			},
			page:     1,
			pageSize: 2,
			want: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-002", EventType: history.ENTERED_BREAKFIX},
			},
		},
		{
			name: "second page",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-002", EventType: history.ENTERED_BREAKFIX},
				{Hostname: "node-003", EventType: history.ENTERED_BREAKFIX},
			},
			page:     2,
			pageSize: 2,
			want: []*history.NodeHistory{
				{Hostname: "node-003", EventType: history.ENTERED_BREAKFIX},
			},
		},
		{
			name:     "empty events",
			events:   []*history.NodeHistory{},
			page:     1,
			pageSize: 2,
			want:     []*history.NodeHistory{},
		},
		{
			name: "page out of bounds",
			events: []*history.NodeHistory{
				{Hostname: "node-001", EventType: history.ENTERED_BREAKFIX},
			},
			page:     2,
			pageSize: 2,
			want:     []*history.NodeHistory{},
		},
		{
			name:     "invalid page number",
			events:   []*history.NodeHistory{},
			page:     -1,
			pageSize: 10,
			want:     []*history.NodeHistory{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := paginateTableRows(tt.events, tt.page, tt.pageSize)
			if len(got) != len(tt.want) {
				t.Errorf("paginateTableRows() length = %v, want %v", len(got), len(tt.want))
				return
			}
			for i := range got {
				if got[i].Hostname != tt.want[i].Hostname {
					t.Errorf("paginateTableRows()[%d].Hostname = %v, want %v", i, got[i].Hostname, tt.want[i].Hostname)
				}
			}
		})
	}
}

func TestMonitorCSVExport(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)

	// Create history module
	mux := http.NewServeMux()
	historyModule, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), logger)
	if err != nil {
		t.Fatalf("failed to create history module: %v", err)
	}

	// Insert test data
	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	err = historyModule.BatchInsert(ctx, []*history.NodeHistory{
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-001",
			WorkflowID: "workflow-001",
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "disk_failure"},
		},
		{
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			Hostname:   "node-001",
			WorkflowID: "workflow-002",
			EventType:  history.ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "OPS-101", "status": "OPEN"},
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	// Create monitor module
	mc := &ModuleConfig{}
	m, err := NewModule(mc, "test-datacenter", historyModule, nil, nil, "", "", logger)
	if err != nil {
		t.Fatalf("failed to create monitor module: %v", err)
	}
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))

	// Create tenant context
	tc := &tenant.TenantContext{
		Datacenter: "test",
		EnvColor:   "#76b900",
	}

	// Wrap mux with middleware that injects tenant context
	wrappedHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(tenant.NewContext(r.Context(), tc))
		mux.ServeHTTP(w, r)
	})

	// Create test server with wrapped handler
	server := httptest.NewServer(wrappedHandler)
	defer server.Close()

	// Test CSV export endpoint
	resp, err := server.Client().Get(server.URL + "/monitor?format=csv")
	if err != nil {
		t.Fatalf("failed to get CSV: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusOK, resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "text/csv") {
		t.Errorf("expected CSV Content-Type, got %s", resp.Header.Get("Content-Type"))
	}
}
