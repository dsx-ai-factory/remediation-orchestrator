// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// TestSharedTemporalWithStarlark tests using a shared Temporal instance
func TestHistoryModulePostgres(t *testing.T) {
	t.Parallel()
	// Create a test environment with shared Temporal
	env := NewTestEnvironment(t,
		WithModuleConfig("testing", ``),
		WithModuleConfig("history", ``),
		WithScript("shared_temporal.star", `
# Simple test script for shared Temporal
def boop():
	history.record_v2("cluster02", "node01", history.ENTERED_BREAKFIX, tags = {"reason": "test"})
	history.record_v2("cluster02", "node01", history.DIAGNOSED)
	history.record_v2("cluster02", "node01", history.ASSIGNED_TO_ENGINEER)
	history.record_v2("cluster02", "node01", history.VALIDATION)
	history.record_v2("cluster02", "node01", history.REPAIR)
	history.record_v2("cluster02", "node01", history.EXITED_BREAKFIX)
	history.record_v2("cluster01", "node02", history.ENTERED_BREAKFIX, tags = {"reason": "test"})
	history.record_v2("cluster01", "node02", history.DIAGNOSED)
	history.record_v2("cluster01", "node02", history.ASSIGNED_TO_ENGINEER)
	history.record_v2("cluster01", "node02", history.VALIDATION)
	history.record_v2("cluster01", "node02", history.REPAIR)
	history.record_v2("cluster01", "node02", history.EXITED_BREAKFIX)

register_workflow(boop)
		`),
	)

	historyMod, err := history.NewModule(&history.ModuleConfig{}, "http://localhost:4444/", env.Pool, worker.NewMockWorker(), slogt.New(t))
	if err != nil {
		t.Fatalf("couldn't initialize test history module: %v", err)
	}

	// Run the workflow
	workflowRun := env.RunWorkflow("shared_temporal.star", "boop", nil)
	err = workflowRun.Get(t.Context(), nil)
	if err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}

	count, err := historyMod.TotalCount(t.Context())
	if err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}
	if count != 12 {
		t.Fatalf("Expected 12 records, got %d", count)
	}

	t.Run("HTTP bucket boundaries", func(t *testing.T) {
		client := &http.Client{Timeout: 5 * time.Second}
		for _, hours := range []int{128, 129} {
			t.Run(fmt.Sprint(hours), func(t *testing.T) {
				start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
				path := fmt.Sprintf("%s/api/v1/history/broken_over_time?from=%s&to=%s&bucket_size=1h", env.ServerURL,
					start.Format(time.RFC3339), start.Add(time.Duration(hours)*time.Hour).Format(time.RFC3339))
				request, requestErr := http.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
				if requestErr != nil {
					t.Fatal(requestErr)
				}
				response, responseErr := client.Do(request)
				if responseErr != nil {
					t.Fatal(responseErr)
				}
				defer response.Body.Close()
				if hours == 129 {
					body, readErr := io.ReadAll(response.Body)
					if readErr != nil {
						t.Fatal(readErr)
					}
					if response.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), "too many buckets") {
						t.Fatalf("129 buckets: HTTP %d: %s", response.StatusCode, body)
					}
					return
				}
				if response.StatusCode != http.StatusOK {
					t.Fatalf("128 buckets: HTTP %d", response.StatusCode)
				}
				var series struct {
					Timestamps []time.Time `json:"timestamps"`
					Counts     []int       `json:"counts"`
					BucketSize string      `json:"bucket_size"`
				}
				if decodeErr := json.NewDecoder(response.Body).Decode(&series); decodeErr != nil {
					t.Fatal(decodeErr)
				}
				if series.BucketSize != "1h" || len(series.Timestamps) != 128 || len(series.Counts) != 128 {
					t.Fatalf("invalid boundary series: %+v", series)
				}
				for i, timestamp := range series.Timestamps {
					if timestamp.Before(start) || !timestamp.Before(start.Add(128*time.Hour)) || series.Counts[i] < 0 {
						t.Fatalf("invalid bucket %d: %+v", i, series)
					}
					if i > 0 && timestamp.Sub(series.Timestamps[i-1]) != time.Hour {
						t.Fatalf("non-hourly timestamp at bucket %d", i)
					}
				}
			})
		}
	})

	t.Run("HTTP residual response contracts", func(t *testing.T) {
		client := &http.Client{Timeout: 5 * time.Second}
		for _, tc := range []struct {
			name, query              string
			invalid, inverted, empty bool
		}{
			{name: "plan window", query: "from=2026-08-25T00:00:00Z&to=2026-08-25T12:00:00Z&bucket_size=1h"},
			{name: "malformed from", query: "from=not-a-date&to=2026-08-02T00:00:00Z&bucket_size=1h", invalid: true},
			{name: "malformed to", query: "from=2026-08-01T00:00:00Z&to=not-a-date&bucket_size=1h", invalid: true},
			{name: "malformed bucket", query: "from=2026-08-01T00:00:00Z&to=2026-08-02T00:00:00Z&bucket_size=abc", invalid: true},
			{name: "zero bucket", query: "from=2026-08-01T00:00:00Z&to=2026-08-02T00:00:00Z&bucket_size=0h", invalid: true},
			{name: "inverted window", query: "from=2026-08-02T00:00:00Z&to=2026-08-01T00:00:00Z&bucket_size=1h", inverted: true},
			{name: "empty historical window", query: "from=2000-01-01T00:00:00Z&to=2000-01-01T06:00:00Z&bucket_size=1h", empty: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				req, requestErr := http.NewRequestWithContext(t.Context(), http.MethodGet, env.ServerURL+"/api/v1/history/broken_over_time?"+tc.query, nil)
				if requestErr != nil {
					t.Fatal(requestErr)
				}
				resp, requestErr := client.Do(req)
				if requestErr != nil {
					t.Fatal(requestErr)
				}
				defer resp.Body.Close()
				body, requestErr := io.ReadAll(resp.Body)
				if requestErr != nil {
					t.Fatal(requestErr)
				}
				if tc.invalid || (tc.inverted && resp.StatusCode >= 400) {
					if resp.StatusCode < 400 || strings.TrimSpace(string(body)) == "" {
						t.Fatalf("expected nonempty error: HTTP %d %s", resp.StatusCode, body)
					}
					var object map[string]json.RawMessage
					if json.Unmarshal(body, &object) == nil {
						for _, key := range []string{"timestamps", "counts"} {
							if _, ok := object[key]; ok {
								t.Fatalf("error contains success field %s: %s", key, body)
							}
						}
					}
					return
				}
				if resp.StatusCode != http.StatusOK {
					t.Fatalf("HTTP %d: %s", resp.StatusCode, body)
				}
				var series struct {
					Timestamps []string
					Counts     []int
				}
				if decodeErr := json.Unmarshal(body, &series); decodeErr != nil {
					t.Fatal(decodeErr)
				}
				if tc.inverted {
					var object map[string]json.RawMessage
					if decodeErr := json.Unmarshal(body, &object); decodeErr != nil {
						t.Fatal(decodeErr)
					}
					if string(object["timestamps"]) != "[]" || string(object["counts"]) != "[]" {
						t.Fatalf("inverted window returned a series: %s", body)
					}
				} else if tc.empty {
					if series.Counts == nil {
						t.Fatalf("missing counts: %s", body)
					}
					for _, count := range series.Counts {
						if count != 0 {
							t.Fatalf("empty window has nonzero counts: %s", body)
						}
					}
				} else if len(series.Timestamps) < 1 || len(series.Timestamps) > 12 {
					t.Fatalf("plan window cardinality: %s", body)
				}
			})
		}
	})

	// test cluster01 isolation
	_, records, err := historyMod.Query(t.Context(), history.QueryConditions{
		EventTypes: []string{history.ENTERED_BREAKFIX},
		ClusterID:  "cluster01",
		Limit:      count + 1,
	})
	if err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("Expected one record, got %d", len(records))
	}
	if records[0].RunID != workflowRun.GetRunID() {
		t.Fatalf("Expected run_id %s, got %s", workflowRun.GetRunID(), records[0].RunID)
	}

	// test cluster02 isolation
	_, records, err = historyMod.Query(t.Context(), history.QueryConditions{
		EventTypes: []string{history.ENTERED_BREAKFIX},
		ClusterID:  "cluster02",
		Limit:      count + 1,
	})
	if err != nil {
		t.Fatalf("Failed to get workflow result: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("Expected one record, got %d", len(records))
	}
	if records[0].ClusterID != "cluster02" {
		t.Fatalf("Expected cluster_id cluster02, got %s", records[0].ClusterID)
	}
}
