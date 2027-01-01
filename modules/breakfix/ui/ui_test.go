// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfixui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/breakfix/episode"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	return New(dbtest.NewMaestroTestDB(t), "", nil, slogt.New(t))
}

func appendRecords(t *testing.T, server *Server, records []*historysdk.Record) error {
	t.Helper()
	for _, record := range records {
		if _, err := server.store.Append(t.Context(), record); err != nil {
			return err
		}
	}
	return nil
}

func TestTableProviderGetData(t *testing.T) {
	ctx := t.Context()
	mod := newTestServer(t)
	var err error

	t.Run("queries", func(t *testing.T) {
		// Insert test data
		baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
		err = appendRecords(t, mod, []*historysdk.Record{
			{
				CreatedAt:  baseTime,
				OccurredAt: baseTime,
				Hostname:   "node-001",
				ClusterID:  "cluster-001",
				WorkflowID: "workflow-001",
				EventType:  episode.ENTERED_BREAKFIX,
				Tags:       map[string]string{"reason": "initial_state"},
			},
			{
				CreatedAt:  baseTime.Add(1 * time.Hour),
				OccurredAt: baseTime.Add(1 * time.Hour),
				Hostname:   "node-001",
				ClusterID:  "cluster-001",
				WorkflowID: "workflow-002",
				EventType:  episode.DIAGNOSED,
				Tags:       map[string]string{"reason": "disk_failure"},
			},
			{
				CreatedAt:  baseTime.Add(2 * time.Hour),
				OccurredAt: baseTime.Add(2 * time.Hour),
				Hostname:   "node-001",
				ClusterID:  "cluster-001",
				WorkflowID: "workflow-003",
				EventType:  episode.ASSIGNED_TO_PROVIDER,
				Tags:       map[string]string{"reason": "starting_repair"},
			},
			{
				CreatedAt:  baseTime.Add(3 * time.Hour),
				OccurredAt: baseTime.Add(3 * time.Hour),
				Hostname:   "node-002",
				ClusterID:  "cluster-001",
				WorkflowID: "workflow-004",
				EventType:  episode.ENTERED_BREAKFIX,
				Tags:       map[string]string{"reason": "initial_state"},
			},
			{
				CreatedAt:  baseTime.Add(4 * time.Hour),
				OccurredAt: baseTime.Add(4 * time.Hour),
				Hostname:   "node-002",
				ClusterID:  "cluster-001",
				WorkflowID: "workflow-005",
				EventType:  episode.DIAGNOSED,
				Tags:       map[string]string{"reason": "network_failure"},
			},
			{
				CreatedAt:  baseTime.Add(5 * time.Hour),
				OccurredAt: baseTime.Add(5 * time.Hour),
				Hostname:   "node-003",
				ClusterID:  "cluster-001",
				WorkflowID: "workflow-006",
				EventType:  episode.ASSIGNED_TO_OPERATOR,
				Tags:       map[string]string{"reason": "failed_autoremediation"},
			},
			{
				CreatedAt:  baseTime.Add(5*time.Hour + 15*time.Minute),
				OccurredAt: baseTime.Add(5*time.Hour + 15*time.Minute),
				Hostname:   "node-003",
				ClusterID:  "cluster-001",
				WorkflowID: "workflow-006",
				EventType:  episode.QUARANTINE,
				Tags:       map[string]string{"reason": "We have to hold these until cloud provider is ready for them.", "ticket": "OPS-777"},
			},
			{
				CreatedAt:  baseTime.Add(6 * time.Hour),
				OccurredAt: baseTime.Add(6 * time.Hour),
				Hostname:   "node-003",
				ClusterID:  "cluster-001",
				WorkflowID: "workflow-007",
				EventType:  episode.EXITED_BREAKFIX,
				Tags:       map[string]string{"reason": "irreparable_damage"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}

		// Create the provider
		provider := &nodeHistoryTableProvider{mod: mod}

		// Test cases
		tests := []struct {
			name           string
			request        htmlutil.TableRequest
			wantTotalItems int
			wantRowCount   int
			validateRows   func(t *testing.T, rows []any) // Function to validate the returned rows
		}{
			{
				name: "default pagination",
				request: htmlutil.TableRequest{
					Page:     1,
					PageSize: 10,
				},
				wantTotalItems: 8, // Total count of our test data
				wantRowCount:   8, // All 8 rows should be returned
				validateRows: func(t *testing.T, rows []any) {
					// Rows should be default sorted by created_at DESC, so first row should be the latest
					firstRow := rows[0].(map[string]any)
					if hostname, ok := firstRow["hostname"].(string); !ok || hostname != "node-003" {
						t.Errorf("Expected first row to be node-003, got %v", firstRow["hostname"])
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
				wantTotalItems: 3, // We have 3 entries for node-001
				wantRowCount:   3,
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
				name: "filter by event_type",
				request: htmlutil.TableRequest{
					Page:     1,
					PageSize: 10,
					Filters:  map[string]string{"event_type": episode.ENTERED_BREAKFIX},
				},
				wantTotalItems: 2, // We have 2 HEALTHY entries
				wantRowCount:   2,
				validateRows: func(t *testing.T, rows []any) {
					for i, row := range rows {
						rowMap := row.(map[string]any)
						if eventType, ok := rowMap["event_type"].(string); !ok || eventType != episode.ENTERED_BREAKFIX {
							t.Errorf("Row %d: Expected event_type to be HEALTHY, got %v", i, eventType)
						}
					}
				},
			},
			{
				name: "pagination - first page",
				request: htmlutil.TableRequest{
					Page:     1,
					PageSize: 3,
				},
				wantTotalItems: 8, // Total count is still all rows
				wantRowCount:   3, // But we only get 3 per page
				validateRows: func(t *testing.T, rows []any) {
					// Verify we have the 3 most recent entries (episode.EXITED_BREAKFIX, episode.QUARANTINE, episode.ASSIGNED_TO_OPERATOR - all node-003)
					expectedHostnames := []string{"node-003", "node-003", "node-003"}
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
					PageSize: 3,
				},
				wantTotalItems: 8,
				wantRowCount:   3,
				validateRows: func(t *testing.T, rows []any) {
					// Verify we have the next 3 entries (episode.DIAGNOSED node-002, episode.ENTERED_BREAKFIX node-002, episode.ASSIGNED_TO_PROVIDER node-001)
					expectedHostnames := []string{"node-002", "node-002", "node-001"}
					for i, expected := range expectedHostnames {
						rowMap := rows[i].(map[string]any)
						if hostname, ok := rowMap["hostname"].(string); !ok || hostname != expected {
							t.Errorf("Row %d: Expected hostname to be %s, got %v", i, expected, hostname)
						}
					}
				},
			},
			{
				name: "pagination - last page",
				request: htmlutil.TableRequest{
					Page:     3,
					PageSize: 3,
				},
				wantTotalItems: 8,
				wantRowCount:   2, // 2 rows on the last page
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
				name: "sort by created_at ASC",
				request: htmlutil.TableRequest{
					Page:       1,
					PageSize:   10,
					SortColumn: "created_at",
					SortDir:    htmlutil.SortAsc,
				},
				wantTotalItems: 8,
				wantRowCount:   8,
				validateRows: func(t *testing.T, rows []any) {
					// First row should be the oldest (node-001 with HEALTHY state)
					firstRow := rows[0].(map[string]any)
					if hostname, ok := firstRow["hostname"].(string); !ok || hostname != "node-001" {
						t.Errorf("Expected first row to be node-001, got %v", firstRow["hostname"])
					}
					if eventType, ok := firstRow["event_type"].(string); !ok || eventType != episode.ENTERED_BREAKFIX {
						t.Errorf("Expected first row state to be episode.ENTERED_BREAKFIX, got %v", eventType)
					}
				},
			},
			{
				name: "combined filter and sort",
				request: htmlutil.TableRequest{
					Page:       1,
					PageSize:   10,
					Filters:    map[string]string{"hostname": "node-001"},
					SortColumn: "created_at",
					SortDir:    htmlutil.SortAsc,
				},
				wantTotalItems: 3,
				wantRowCount:   3,
				validateRows: func(t *testing.T, rows []any) {
					// Should be sorted from oldest to newest
					expected := []string{episode.ENTERED_BREAKFIX, episode.DIAGNOSED, episode.ASSIGNED_TO_PROVIDER}
					for i, expectedState := range expected {
						rowMap := rows[i].(map[string]any)
						if state, ok := rowMap["event_type"].(string); !ok || state != expectedState {
							t.Errorf("Row %d: Expected state to be %s, got %v", i, expectedState, state)
						}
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
	})

	t.Run("empty_results", func(t *testing.T) {
		emptyMod := newTestServer(t)
		provider := &nodeHistoryTableProvider{mod: emptyMod}

		result, err := provider.GetData(ctx, htmlutil.TableRequest{
			Page:     1,
			PageSize: 10,
		})
		if err != nil {
			t.Fatalf("GetData() error = %v", err)
		}

		if result.TotalItems != 0 {
			t.Errorf("Expected empty result to have TotalItems = 0, got %d", result.TotalItems)
		}

		if len(result.Rows) != 0 {
			t.Errorf("Expected empty result to have 0 rows, got %d", len(result.Rows))
		}
	})

	t.Run("error_handling", func(t *testing.T) {
		provider := &nodeHistoryTableProvider{mod: mod}

		// Test with invalid filter column (causes SQL error)
		_, err := provider.GetData(ctx, htmlutil.TableRequest{
			Page:     1,
			PageSize: 10,
			Filters:  map[string]string{"non_existent_column": "value"},
		})

		if err == nil {
			t.Error("Expected error when using invalid filter column, got nil")
		}
	})
}

func TestHistoryTableTenantIsolation(t *testing.T) {
	server := newTestServer(t)
	for _, tt := range []struct{ id, hostname string }{
		{"11111111-1111-1111-1111-111111111111", "tenant-one-node"},
		{"22222222-2222-2222-2222-222222222222", "tenant-two-node"},
	} {
		ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tt.id)
		if _, err := server.store.Append(ctx, &historysdk.Record{Hostname: tt.hostname, EventType: historysdk.SEEN}); err != nil {
			t.Fatal(err)
		}
	}
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), "11111111-1111-1111-1111-111111111111")
	ctx = tenant.NewContext(ctx, &tenant.TenantContext{TenantID: "tenant-one"})
	for _, query := range []string{"", "?group_by=event_type", "?format=csv"} {
		for _, htmx := range []bool{false, true} {
			req := httptest.NewRequest(http.MethodGet, HistoryPath+query, nil).WithContext(ctx)
			if htmx {
				req.Header.Set("HX-Request", "true")
			}
			rec := httptest.NewRecorder()
			server.History(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s: %d: %s", req.URL, rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, "tenant-one-node") || strings.Contains(body, "tenant-two-node") {
				t.Fatalf("GET %s: tenant isolation failed: %s", req.URL, body)
			}
			if query != "?format=csv" && !strings.Contains(body, HistoryPath) {
				t.Fatalf("GET %s: missing canonical table URLs", req.URL)
			}
		}
	}
}

func TestEventTypeMetadataIncludesRepair(t *testing.T) {
	found := false
	for _, eventType := range AllEventTypes {
		if eventType == episode.REPAIR {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected AllEventTypes to include %s", episode.REPAIR)
	}

	if color := GetEventTypeBadgeColor(episode.REPAIR); color != "yellow-nova" {
		t.Fatalf("expected episode.REPAIR badge color to be yellow-nova, got %s", color)
	}

	infoList := GetEventTypeInfoList()
	found = false
	for _, info := range infoList {
		if info.Name == episode.REPAIR {
			found = true
			if info.Color != "yellow-nova" {
				t.Fatalf("expected episode.REPAIR info color yellow-nova, got %s", info.Color)
			}
			break
		}
	}
	if !found {
		t.Fatalf("expected GetEventTypeInfoList to include %s", episode.REPAIR)
	}
}
