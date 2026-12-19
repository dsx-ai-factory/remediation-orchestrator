// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

type validationCall struct {
	method string
	id     string
	query  url.Values
}

type mockValidationReader struct {
	call    validationCall
	err     error
	catalog screentest.TestMetricCatalog
	metrics results.MetricTrendResult
	link    screentest.ArtifactDownloadLink
	health  screentest.NodeHealthHistoryPage
}

func (m *mockValidationReader) Runs(_ context.Context, query url.Values) (screentest.RunsPage, error) {
	m.call = validationCall{method: "Runs", query: query}
	return screentest.RunsPage{TotalCount: 7, Page: 1, PageSize: 100}, m.err
}

func (m *mockValidationReader) TestResults(_ context.Context, query url.Values) (screentest.TestResultsPage, error) {
	m.call = validationCall{method: "TestResults", query: query}
	return screentest.TestResultsPage{TotalCount: 7, Page: 1, PageSize: 100}, m.err
}

func (m *mockValidationReader) RunSummaries(_ context.Context, workflowID string, query url.Values) (screentest.RunSummariesPage, error) {
	m.call = validationCall{method: "RunSummaries", id: workflowID, query: query}
	return screentest.RunSummariesPage{TotalCount: 7, Page: 1, PageSize: 100}, m.err
}

func (m *mockValidationReader) RunFailures(_ context.Context, workflowID string, query url.Values) (screentest.RunFailuresPage, error) {
	m.call = validationCall{method: "RunFailures", id: workflowID, query: query}
	return screentest.RunFailuresPage{TotalCount: 7, Page: 1, PageSize: 100}, m.err
}

func (m *mockValidationReader) RunNodeGroups(_ context.Context, workflowID string, query url.Values) (screentest.RunNodeGroupsPage, error) {
	m.call = validationCall{method: "RunNodeGroups", id: workflowID, query: query}
	return screentest.RunNodeGroupsPage{TotalCount: 7, Page: 1, PageSize: 100}, m.err
}

func (m *mockValidationReader) NodeGroupRun(_ context.Context, runID string) (screentest.NodeGroupRunIDs, error) {
	m.call = validationCall{method: "NodeGroupRun", id: runID}
	return screentest.NodeGroupRunIDs{WorkflowID: "group-wf", ChildRunID: runID}, m.err
}

func (m *mockValidationReader) MetricsCatalog(context.Context) (screentest.TestMetricCatalog, error) {
	m.call = validationCall{method: "MetricsCatalog"}
	return m.catalog, m.err
}

func (m *mockValidationReader) MetricsData(_ context.Context, query url.Values) (*results.MetricTrendResult, error) {
	m.call = validationCall{method: "MetricsData", query: query}
	if m.err != nil {
		return nil, m.err
	}
	return &m.metrics, nil
}

func (m *mockValidationReader) RunArtifacts(_ context.Context, workflowID string, query url.Values) (screentest.RunArtifactsPage, error) {
	m.call = validationCall{method: "RunArtifacts", id: workflowID, query: query}
	return screentest.RunArtifactsPage{TotalCount: 7, Page: 1, PageSize: 100}, m.err
}

func (m *mockValidationReader) ArtifactDownloadURL(_ context.Context, artifactID int64) (screentest.ArtifactDownloadLink, error) {
	m.call = validationCall{method: "ArtifactDownloadURL", id: strconv.FormatInt(artifactID, 10)}
	return m.link, m.err
}

func (m *mockValidationReader) NodeHealthHistory(_ context.Context, query url.Values) (screentest.NodeHealthHistoryPage, error) {
	m.call = validationCall{method: "NodeHealthHistory", query: query}
	return m.health, m.err
}

func TestValidationTools(t *testing.T) {
	const wantPage = `{"data":null,"total_count":7,"page":1,"page_size":100,"has_more":false}`
	tests := []struct {
		name     string
		call     func(validationReader) (*mcp.CallToolResult, any, error)
		wantCall validationCall
		wantText string
		wantErr  string
	}{
		{
			name: "runs sends only the set filters",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationRuns(r)(context.Background(), nil, &ValidationRunsParams{
					ScriptName: []string{"a.star", "b.star"},
					Tags:       []string{"burn-in"},
					RunID:      "orch-run",
					SortDir:    "asc",
					Page:       intPtr(2),
					PageSize:   intPtr(250),
				})
			},
			wantCall: validationCall{method: "Runs", query: url.Values{
				"script_name": {"a.star,b.star"},
				"tags":        {"burn-in"},
				"run_id":      {"orch-run"},
				"sort_dir":    {"asc"},
				"page":        {"2"},
				"page_size":   {"250"},
			}},
			wantText: wantPage,
		},
		{
			name: "runs without parameters sends an empty query",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationRuns(r)(context.Background(), nil, &ValidationRunsParams{})
			},
			wantCall: validationCall{method: "Runs", query: url.Values{}},
			wantText: wantPage,
		},
		{
			name: "test results sends every filter",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationTestResults(r)(context.Background(), nil, &ValidationTestResultsParams{
					HostStatus:       []string{"FAILED", "ERRORED"},
					DatacenterNodeID: "SN123",
					WorkflowID:       "orch-wf",
					ChildRunID:       "child-run",
					Tags:             []string{"t1", "t2"},
					From:             "2026-08-18T00:00:00Z",
					To:               "2026-08-18T23:59:59Z",
					Sort:             "hostname",
					SortDir:          "asc",
					Page:             intPtr(3),
					PageSize:         intPtr(50),
				})
			},
			wantCall: validationCall{method: "TestResults", query: url.Values{
				"host_status":        {"FAILED,ERRORED"},
				"datacenter_node_id": {"SN123"},
				"workflow_id":        {"orch-wf"},
				"child_run_id":       {"child-run"},
				"tags":               {"t1,t2"},
				"from":               {"2026-08-18T00:00:00Z"},
				"to":                 {"2026-08-18T23:59:59Z"},
				"sort":               {"hostname"},
				"sort_dir":           {"asc"},
				"page":               {"3"},
				"page_size":          {"50"},
			}},
			wantText: wantPage,
		},
		{
			name: "run summaries sends the workflow and the page",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationRunSummaries(r)(context.Background(), nil, &ValidationRunPageParams{WorkflowID: "orch-wf", Page: intPtr(2)})
			},
			wantCall: validationCall{method: "RunSummaries", id: "orch-wf", query: url.Values{"page": {"2"}}},
			wantText: wantPage,
		},
		{
			name: "run failures sends the workflow and the page size",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationRunFailures(r)(context.Background(), nil, &ValidationRunPageParams{WorkflowID: "orch-wf", PageSize: intPtr(10)})
			},
			wantCall: validationCall{method: "RunFailures", id: "orch-wf", query: url.Values{"page_size": {"10"}}},
			wantText: wantPage,
		},
		{
			name: "node groups sends the phase",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationNodeGroups(r)(context.Background(), nil, &ValidationNodeGroupsParams{WorkflowID: "orch-wf", PhaseNumber: intPtr(2)})
			},
			wantCall: validationCall{method: "RunNodeGroups", id: "orch-wf", query: url.Values{"phase_number": {"2"}}},
			wantText: wantPage,
		},
		{
			name: "node group run returns the workflow ID",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationNodeGroupRun(r)(context.Background(), nil, &ValidationNodeGroupRunParams{RunID: "child-run"})
			},
			wantCall: validationCall{method: "NodeGroupRun", id: "child-run"},
			wantText: `{"workflow_id":"group-wf","child_run_id":"child-run"}`,
		},
		{
			name: "artifacts sends the workflow and the page",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationArtifacts(r)(context.Background(), nil, &ValidationRunPageParams{WorkflowID: "orch-wf", Page: intPtr(2), PageSize: intPtr(50)})
			},
			wantCall: validationCall{method: "RunArtifacts", id: "orch-wf", query: url.Values{"page": {"2"}, "page_size": {"50"}}},
			wantText: wantPage,
		},
		{
			name: "artifact download URL returns the link",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationArtifactDownloadURL(r)(context.Background(), nil, &ValidationArtifactDownloadURLParams{ArtifactID: 7})
			},
			wantCall: validationCall{method: "ArtifactDownloadURL", id: "7"},
			wantText: `{"artifact_id":7,"name":"nccl.log","url":"https://s3.example.com/presigned?X-Amz-Date=20261216T000000Z&X-Amz-Signature=abc","method":"GET","expires_at":"2026-12-16T01:00:00Z"}`,
		},
		{
			name: "metrics catalog returns the catalog",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsCatalog(r)(context.Background(), nil, &ValidationMetricsCatalogParams{})
			},
			wantCall: validationCall{method: "MetricsCatalog"},
			wantText: `{"test_metrics":{"hpl":["gflops"],"nccl_all_reduce":["busbw"]},"lookback_days":30}`,
		},
		{
			name: "metrics catalog with names_only returns the test names",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsCatalog(r)(context.Background(), nil, &ValidationMetricsCatalogParams{NamesOnly: true})
			},
			wantCall: validationCall{method: "MetricsCatalog"},
			wantText: `{"test_names":["hpl","nccl_all_reduce"],"lookback_days":30}`,
		},
		{
			name: "metrics catalog with test_name returns one test",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsCatalog(r)(context.Background(), nil, &ValidationMetricsCatalogParams{TestName: "nccl_all_reduce"})
			},
			wantCall: validationCall{method: "MetricsCatalog"},
			wantText: `{"test_metrics":{"nccl_all_reduce":["busbw"]},"lookback_days":30}`,
		},
		{
			name: "metrics catalog with an unknown test_name returns no tests",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsCatalog(r)(context.Background(), nil, &ValidationMetricsCatalogParams{TestName: "NCCL_ALL_REDUCE"})
			},
			wantCall: validationCall{method: "MetricsCatalog"},
			wantText: `{"test_metrics":{},"lookback_days":30}`,
		},
		{
			name: "metrics data sends every filter",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsData(r)(context.Background(), nil, &ValidationMetricsDataParams{
					TestName:   "nccl_all_reduce",
					MetricName: "busbw",
					From:       "2026-08-18T00:00:00Z",
					To:         "2026-08-19T00:00:00Z",
					NodeFilter: "node[001-004]",
					Tags:       []string{"t1", "t2"},
					HWConfig:   "gb200",
					SWConfig:   "r580",
				})
			},
			wantCall: validationCall{method: "MetricsData", query: url.Values{
				"test_name":   {"nccl_all_reduce"},
				"metric_name": {"busbw"},
				"from":        {"2026-08-18T00:00:00Z"},
				"to":          {"2026-08-19T00:00:00Z"},
				"node_filter": {"node[001-004]"},
				"tags":        {"t1,t2"},
				"hw_config":   {"gb200"},
				"sw_config":   {"r580"},
			}},
			wantText: `{"unit":"GB/s","stats":{"count":2,"mean":0,"median":0,"std_dev":0,"p10":0,"p90":0,"min":0,"max":0,"outlier_count":0},"trend_buckets":[]}`,
		},
		{
			name: "runs rejects a list item with a comma",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationRuns(r)(context.Background(), nil, &ValidationRunsParams{
					ScriptName: []string{"a.star", "b.star,c.star"},
				})
			},
			wantErr: `script_name item "b.star,c.star" contains a comma. Send each value as a separate item`,
		},
		{
			name: "test results rejects a list item with a comma",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationTestResults(r)(context.Background(), nil, &ValidationTestResultsParams{
					Tags: []string{"t1,t2"},
				})
			},
			wantErr: `tags item "t1,t2" contains a comma. Send each value as a separate item`,
		},
		{
			name: "metrics data rejects a tag with a comma",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsData(r)(context.Background(), nil, &ValidationMetricsDataParams{
					Tags: []string{"t1,t2"},
				})
			},
			wantErr: `tags item "t1,t2" contains a comma. Send each value as a separate item`,
		},
		{
			name: "metrics data rejects an unknown section",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsData(r)(context.Background(), nil, &ValidationMetricsDataParams{
					Include: []string{"stats", "points"},
				})
			},
			wantErr: `include item "points" is not known. Use stats, trend_buckets, hist_buckets, box_buckets, scatter_points`,
		},
		{
			name: "metrics data rejects max_scatter_points without scatter_points",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsData(r)(context.Background(), nil, &ValidationMetricsDataParams{
					MaxScatterPoints: intPtr(10),
				})
			},
			wantErr: "max_scatter_points is set, but include does not have scatter_points",
		},
		{
			name: "metrics data rejects max_scatter_points out of range",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsData(r)(context.Background(), nil, &ValidationMetricsDataParams{
					Include:          []string{"scatter_points"},
					MaxScatterPoints: intPtr(5001),
				})
			},
			wantErr: "max_scatter_points must be from 1 to 5000, got 5001",
		},
		{
			name: "metrics data rejects max_scatter_points 0",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsData(r)(context.Background(), nil, &ValidationMetricsDataParams{
					Include:          []string{"scatter_points"},
					MaxScatterPoints: intPtr(0),
				})
			},
			wantErr: "max_scatter_points must be from 1 to 5000, got 0",
		},
		{
			name: "metrics catalog rejects names_only with test_name",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationMetricsCatalog(r)(context.Background(), nil, &ValidationMetricsCatalogParams{NamesOnly: true, TestName: "hpl"})
			},
			wantErr: "names_only and test_name are set. Set only one of them",
		},
		{
			name: "run summaries without workflow_id",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationRunSummaries(r)(context.Background(), nil, &ValidationRunPageParams{})
			},
			wantErr: "workflow_id is required",
		},
		{
			name: "run failures without workflow_id",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationRunFailures(r)(context.Background(), nil, &ValidationRunPageParams{})
			},
			wantErr: "workflow_id is required",
		},
		{
			name: "node groups without workflow_id",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationNodeGroups(r)(context.Background(), nil, &ValidationNodeGroupsParams{})
			},
			wantErr: "workflow_id is required",
		},
		{
			name: "artifacts without workflow_id",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationArtifacts(r)(context.Background(), nil, &ValidationRunPageParams{})
			},
			wantErr: "workflow_id is required",
		},
		{
			name: "artifact download URL without artifact_id",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationArtifactDownloadURL(r)(context.Background(), nil, &ValidationArtifactDownloadURLParams{})
			},
			wantErr: "artifact_id is required",
		},
		{
			name: "node group run without run_id",
			call: func(r validationReader) (*mcp.CallToolResult, any, error) {
				return handleValidationNodeGroupRun(r)(context.Background(), nil, &ValidationNodeGroupRunParams{})
			},
			wantErr: "run_id is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reader := &mockValidationReader{
				catalog: screentest.TestMetricCatalog{TestMetrics: map[string][]string{"nccl_all_reduce": {"busbw"}, "hpl": {"gflops"}}, LookbackDays: 30},
				metrics: results.MetricTrendResult{Unit: "GB/s", Stats: results.MetricStats{Count: 2}},
				link: screentest.ArtifactDownloadLink{
					ArtifactID: 7,
					Name:       "nccl.log",
					URL:        "https://s3.example.com/presigned?X-Amz-Date=20261216T000000Z&X-Amz-Signature=abc",
					Method:     "GET",
					ExpiresAt:  time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC),
				},
			}
			res, _, err := tt.call(reader)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				if reader.call.method != "" {
					t.Errorf("reader called with %+v, want no call", reader.call)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(reader.call, tt.wantCall) {
				t.Errorf("reader call = %+v, want %+v", reader.call, tt.wantCall)
			}
			if text := toolResultText(t, res); text != tt.wantText {
				t.Errorf("result = %s, want %s", text, tt.wantText)
			}
		})
	}
}

func TestValidationTools_ReaderError(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		call func(validationReader) (*mcp.CallToolResult, any, error)
	}{
		{name: "runs", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationRuns(r)(ctx, nil, &ValidationRunsParams{})
		}},
		{name: "test results", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationTestResults(r)(ctx, nil, &ValidationTestResultsParams{})
		}},
		{name: "run summaries", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationRunSummaries(r)(ctx, nil, &ValidationRunPageParams{WorkflowID: "unknown"})
		}},
		{name: "run failures", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationRunFailures(r)(ctx, nil, &ValidationRunPageParams{WorkflowID: "unknown"})
		}},
		{name: "node groups", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationNodeGroups(r)(ctx, nil, &ValidationNodeGroupsParams{WorkflowID: "unknown"})
		}},
		{name: "node group run", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationNodeGroupRun(r)(ctx, nil, &ValidationNodeGroupRunParams{RunID: "unknown"})
		}},
		{name: "artifacts", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationArtifacts(r)(ctx, nil, &ValidationRunPageParams{WorkflowID: "unknown"})
		}},
		{name: "artifact download URL", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationArtifactDownloadURL(r)(ctx, nil, &ValidationArtifactDownloadURLParams{ArtifactID: 7})
		}},
		{name: "node health history", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationNodeHealthHistory(r)(ctx, nil, &ValidationNodeHealthHistoryParams{})
		}},
		{name: "metrics catalog", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationMetricsCatalog(r)(ctx, nil, &ValidationMetricsCatalogParams{})
		}},
		{name: "metrics data", call: func(r validationReader) (*mcp.CallToolResult, any, error) {
			return handleValidationMetricsData(r)(ctx, nil, &ValidationMetricsDataParams{})
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantErr := errors.New("reader failed")
			res, _, err := tt.call(&mockValidationReader{err: wantErr})
			if !errors.Is(err, wantErr) {
				t.Errorf("error = %v, want %v", err, wantErr)
			}
			if res != nil {
				t.Errorf("result = %+v, want nil", res)
			}
		})
	}
}

func toolResultText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil || len(res.Content) != 1 {
		t.Fatalf("result = %+v, want one content item", res)
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content type = %T, want *mcp.TextContent", res.Content[0])
	}
	if !json.Valid([]byte(text.Text)) {
		t.Fatalf("result is not JSON: %s", text.Text)
	}
	return text.Text
}
