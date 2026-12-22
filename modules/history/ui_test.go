// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router/routertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/userpreference"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestHistory_RunLocalWebServer(t *testing.T) {
	// Comment the next line to run the server locally
	t.Skip("Skipping test: used for local testing only")

	ctx := t.Context()
	pool := dbtest.NewMaestroLocalDB(t)
	fmt.Println("Populating database...")
	_, err := PrepopulateDB(ctx, pool, 1, 250, false)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mod, err := NewModule(&ModuleConfig{}, "http://localhost:4444/", pool, worker.NewMockWorker(), slogt.New(t))
	if err != nil {
		t.Fatal(err)
	}
	mod.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))

	handler := routertest.WithContext("local-test-dc", "#76b900", staticurl.NoopProvider(), mux)

	fmt.Println("Starting web server on port :4444")
	fmt.Println("Visit http://localhost:4444/history or http://localhost:4444/api/v1/node_history or http://localhost:4444/api/v1/rg or http://localhost:4444/api/v1/node_history_snapshot or http://localhost:4444/api/v1/rg_snapshot")
	http.ListenAndServe(":4444", handler)
}

func TestModule_RegisterAuthorizedRoutes(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}

	mux := http.NewServeMux()
	mod.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	handler := routertest.WithContext("local-test-dc", "#76b900", staticurl.NoopProvider(), mux)

	for _, tt := range []struct {
		name string
		path string
	}{
		{name: "api", path: "/api/v1/history/query"},
		{name: "ui", path: "/breakfix/history"},
		{name: "analytics", path: "/breakfix/analytics"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("expected status %d, got %d: %s", http.StatusOK, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestHistory_WebRequests(t *testing.T) {
	// Prep
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}

	tc := &tenant.TenantContext{
		Datacenter: "local-test-dc",
		EnvColor:   "#76b900",
	}

	processBody := func(webHandler func(w http.ResponseWriter, r *http.Request), url string, f func(body string)) {
		w := httptest.NewRecorder()
		r, _ := http.NewRequest("GET", url, nil)
		requestCtx := tenant.NewContext(r.Context(), tc)
		requestCtx = rbac.ContextWithScopeChecker(requestCtx, func(_ context.Context, scope string) bool {
			return scope == rbac.ScopeSiteAdmin
		})
		r = r.WithContext(requestCtx)
		webHandler(w, r)
		res := w.Result()
		body, _ := io.ReadAll(res.Body)
		f(string(body))
	}
	validateCounts := func(webHandler func(w http.ResponseWriter, r *http.Request), url string, counts map[string]int) {
		processBody(webHandler, url, func(body string) {
			for pattern, expected := range counts {
				actual := strings.Count(body, pattern)
				if actual != expected {
					// Dump context around each occurrence to diagnose
					idx := 0
					for i := 0; i < actual; i++ {
						pos := strings.Index(body[idx:], pattern)
						if pos < 0 {
							break
						}
						absPos := idx + pos
						start := absPos - 80
						if start < 0 {
							start = 0
						}
						end := absPos + len(pattern) + 80
						if end > len(body) {
							end = len(body)
						}
						t.Logf("  occurrence %d of '%s' at pos %d: ...%s...", i+1, pattern, absPos, body[start:end])
						idx = absPos + len(pattern)
					}
					t.Fatalf("Expected '%s' to appear %d times, found %d in %s", pattern, expected, actual, url)
				}
			}
		})
	}

	// Add some data
	n, err := PrepopulateDB(ctx, mod.pool, 1, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	_, allRecords, err := mod.Query(ctx, QueryConditions{
		Limit: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(allRecords) != n {
		t.Fatalf("Expected %d records to be created, found %d", n, len(allRecords))
	}
	countByEventType := map[string]int{}
	countByHostName := map[string]int{}
	countByBreakfix := map[int]int{}
	countByWorkflow := map[string]int{}
	for _, rec := range allRecords {
		countByEventType[rec.EventType]++
		countByHostName[rec.Hostname]++
		countByBreakfix[rec.BreakfixID]++
		countByWorkflow[rec.WorkflowID]++
	}
	// PrepopulateDB(1, 2, false) creates 2 nodes (e.g. gpu-x100-0001, gpu-x100-0002); use actual hostnames/workflows for validation
	var hostnames []string
	for h := range countByHostName {
		hostnames = append(hostnames, h)
	}
	sort.Strings(hostnames)
	if len(hostnames) != 2 {
		t.Fatalf("Expected 2 distinct hostnames from PrepopulateDB(1, 2, false), got %d: %v", len(hostnames), hostnames)
	}
	hostname1, hostname2 := hostnames[0], hostnames[1]
	workflow1, workflow2 := "wf"+hostname1[strings.LastIndex(hostname1, "-"):], "wf"+hostname2[strings.LastIndex(hostname2, "-"):]

	validateCounts(mod.historyUI().History, "/breakfix/history?page_size=1000", map[string]int{
		hostname1: countByHostName[hostname1] * 6, // In filter onclick, link text, link URL, copy button value, tooltip content, filter tooltip
		hostname2: countByHostName[hostname2] * 6,
		workflow1: countByWorkflow[workflow1] * 2, // In 2 RowAction hrefs: Timeline and Debug
		workflow2: countByWorkflow[workflow2] * 2,
		string(FormatEventTypeBadge(ENTERED_BREAKFIX)): countByEventType[ENTERED_BREAKFIX],
	})
	if countByBreakfix[0] == 0 {
		t.Fatal("expected history events without a breakfix session")
	}
	for _, path := range []string{"/breakfix/history?page_size=1000", "/breakfix/history?page_size=1000&group_by=event_type"} {
		validateCounts(mod.historyUI().History, path, map[string]int{
			"inp.value='0'": 0,
			"inp.value='1'": countByBreakfix[1],
			"inp.value='2'": countByBreakfix[2],
			"inp.value='3'": countByBreakfix[3],
			"inp.value='4'": countByBreakfix[4],
		})
	}
	validateCounts(mod.apiQuery, "/api/v1/node_history", map[string]int{
		`"` + hostname1 + `"`:        countByHostName[hostname1],
		`"` + hostname2 + `"`:        countByHostName[hostname2],
		`"` + workflow1 + `"`:        countByWorkflow[workflow1],
		`"` + workflow2 + `"`:        countByWorkflow[workflow2],
		`"` + ENTERED_BREAKFIX + `"`: countByEventType[ENTERED_BREAKFIX],
		`"` + EXITED_BREAKFIX + `"`:  countByEventType[EXITED_BREAKFIX],
		`"` + SEEN + `"`:             countByEventType[SEEN],
		`"id"`:                       n,
		`"created_at"`:               n,
		`"occurred_at"`:              n,
		`"event_type"`:               n,
		`"hostname"`:                 n,
		`"workflow_id"`:              n,
		`"breakfix_id":1`:            countByBreakfix[1],
		`"breakfix_id":2`:            countByBreakfix[2],
		`"breakfix_id":3`:            countByBreakfix[3],
		`"breakfix_id":4`:            countByBreakfix[4],
	})
	validateCounts(mod.apiQuery, "/api/v1/node_history?offset=1", map[string]int{
		`"id"`: n - 1,
	})
	validateCounts(mod.apiQuery, "/api/v1/node_history?offset="+strconv.Itoa(n), map[string]int{
		`"id"`: 0,
	})
	validateCounts(mod.apiQuery, "/api/v1/node_history?limit=1", map[string]int{
		`"id"`:                  1,
		allRecords[0].EventType: 1,
	})
	validateCounts(mod.apiQuery, "/api/v1/node_history?event_types=ENTERED_BREAKFIX", map[string]int{
		`"id"`:                       countByEventType[ENTERED_BREAKFIX],
		`"` + ENTERED_BREAKFIX + `"`: countByEventType[ENTERED_BREAKFIX],
		`"` + EXITED_BREAKFIX + `"`:  0,
		`"` + SEEN + `"`:             0,
	})
	validateCounts(mod.apiQuery, "/api/v1/node_history?event_types=exited_breakfix", map[string]int{
		`"id"`:                       countByEventType[EXITED_BREAKFIX],
		`"` + EXITED_BREAKFIX + `"`:  countByEventType[EXITED_BREAKFIX],
		`"` + ENTERED_BREAKFIX + `"`: 0,
		`"` + SEEN + `"`:             0,
	})
	validateCounts(mod.apiRGQuery, "/api/v1/rg", map[string]int{
		`"` + hostname1 + `"`:        countByHostName[hostname1],
		`"` + hostname2 + `"`:        countByHostName[hostname2],
		`"` + ENTERED_BREAKFIX + `"`: countByEventType[ENTERED_BREAKFIX],
		`"` + EXITED_BREAKFIX + `"`:  countByEventType[EXITED_BREAKFIX],
		`"id"`:                       n,
		`"created"`:                  n,
		`"occurred"`:                 n,
		`"owner"`:                    n - countByEventType[SEEN] - countByEventType[UNSEEN],
	})
	validateCounts(mod.apiBroken, "/api/v1/broken_node_history", map[string]int{
		`"` + ENTERED_BREAKFIX + `"`: countByEventType[ENTERED_BREAKFIX] - countByEventType[EXITED_BREAKFIX],
	})
	validateCounts(mod.apiRGBroken, "/api/v1/broken_rg", map[string]int{
		`"` + ENTERED_BREAKFIX + `"`: countByEventType[ENTERED_BREAKFIX] - countByEventType[EXITED_BREAKFIX],
	})

	// Time range filtering
	validateCounts(mod.apiQuery, "/api/v1/node_history?from="+allRecords[n/2].OccurredAt.Format(time.RFC3339), map[string]int{
		`"id"`: (n + 1) / 2,
	})
	validateCounts(mod.apiQuery, "/api/v1/node_history?to="+allRecords[n/2].OccurredAt.Format(time.RFC3339), map[string]int{
		`"id"`: n / 2,
	})
}

func TestHistory_ApiBrokenOverTime(t *testing.T) {
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}

	// Create test data with known timeline
	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	err = mod.BatchInsert(ctx, []*NodeHistory{
		// Node 1: Enters breakfix at baseTime, exits at baseTime+2h
		{
			OccurredAt: baseTime,
			Hostname:   "node-001",
			ClusterID:  "cluster-001",
			WorkflowID: "wf-001",
			EventType:  ENTERED_BREAKFIX,
		},
		{
			OccurredAt: baseTime.Add(2 * time.Hour),
			Hostname:   "node-001",
			ClusterID:  "cluster-001",
			WorkflowID: "wf-001",
			EventType:  EXITED_BREAKFIX,
		},
		// Node 2: Enters breakfix at baseTime+1h, no exit
		{
			OccurredAt: baseTime.Add(1 * time.Hour),
			Hostname:   "node-002",
			ClusterID:  "cluster-001",
			WorkflowID: "wf-002",
			EventType:  ENTERED_BREAKFIX,
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	// Test the API with query parameters
	fromTime := baseTime.Format(time.RFC3339)
	toTime := baseTime.Add(3 * time.Hour).Format(time.RFC3339)
	url := fmt.Sprintf("/api/v1/history/broken_over_time?from=%s&to=%s&bucket_size=1h", fromTime, toTime)

	w := httptest.NewRecorder()
	r, _ := http.NewRequest("GET", url, nil)
	mod.apiBrokenOverTime(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("Expected status 200, got %d: %s", w.Code, w.Body.String())
	}

	// Parse the JSON response
	var response apiBrokenOverTimeResponse
	err = json.Unmarshal(w.Body.Bytes(), &response)
	if err != nil {
		t.Fatalf("Failed to parse JSON response: %v", err)
	}

	// Verify the response structure
	if response.BucketSize != "1h" {
		t.Errorf("Expected bucket_size '1h', got '%s'", response.BucketSize)
	}

	if len(response.Timestamps) != 3 {
		t.Fatalf("Expected 3 timestamps, got %d", len(response.Timestamps))
	}

	if len(response.Counts) != 3 {
		t.Fatalf("Expected 3 counts, got %d", len(response.Counts))
	}

	// Expected counts: [1, 2, 1] (same as in the unit test)
	expectedCounts := []int{1, 2, 1}
	for i, expected := range expectedCounts {
		if response.Counts[i] != expected {
			t.Errorf("Bucket %d: expected count %d, got %d", i, expected, response.Counts[i])
		}
	}

	// Verify timestamps are properly formatted
	for i, timestampStr := range response.Timestamps {
		_, err := time.Parse(time.RFC3339, timestampStr)
		if err != nil {
			t.Errorf("Timestamp %d is not valid RFC3339: %s", i, timestampStr)
		}
	}
}

func TestHistory_ApiBrokenOverTime_ErrorCases(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}

	testCases := []struct {
		name           string
		url            string
		expectedStatus int
	}{
		{
			name:           "missing from parameter",
			url:            "/api/v1/history/broken_over_time?to=2023-01-01T12:00:00Z",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "missing to parameter",
			url:            "/api/v1/history/broken_over_time?from=2023-01-01T12:00:00Z",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "invalid from time format",
			url:            "/api/v1/history/broken_over_time?from=invalid&to=2023-01-01T12:00:00Z",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "invalid to time format",
			url:            "/api/v1/history/broken_over_time?from=2023-01-01T12:00:00Z&to=invalid",
			expectedStatus: http.StatusBadRequest,
		},
		{
			name:           "invalid bucket size",
			url:            "/api/v1/history/broken_over_time?from=2023-01-01T12:00:00Z&to=2023-01-01T13:00:00Z&bucket_size=invalid",
			expectedStatus: http.StatusBadRequest,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r, _ := http.NewRequest("GET", tc.url, nil)
			mod.apiBrokenOverTime(w, r)

			if w.Code != tc.expectedStatus {
				t.Errorf("Expected status %d, got %d: %s", tc.expectedStatus, w.Code, w.Body.String())
			}
		})
	}
}

func TestHistory_CSVExport(t *testing.T) {
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("couldn't instantiate module: %v", err)
	}

	// Insert test data
	baseTime := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	err = mod.BatchInsert(ctx, []*NodeHistory{
		{
			CreatedAt:  baseTime,
			OccurredAt: baseTime,
			Hostname:   "node-001",
			ClusterID:  "cluster-001",
			WorkflowID: "workflow-001",
			EventType:  ENTERED_BREAKFIX,
			Tags:       map[string]string{"reason": "disk_failure"},
		},
		{
			CreatedAt:  baseTime.Add(1 * time.Hour),
			OccurredAt: baseTime.Add(1 * time.Hour),
			Hostname:   "node-001",
			ClusterID:  "cluster-001",
			WorkflowID: "workflow-002",
			EventType:  ASSIGNED_TO_ENGINEER,
			Tags:       map[string]string{"ticket": "OPS-101", "status": "OPEN"},
		},
	})
	if err != nil {
		t.Fatalf("failed to insert test data: %v", err)
	}

	tc := &tenant.TenantContext{
		Datacenter: "test",
		EnvColor:   "#76b900",
	}

	// Test CSV export endpoint
	w := httptest.NewRecorder()
	r, _ := http.NewRequest("GET", "/breakfix/history?format=csv", nil)
	r = r.WithContext(tenant.NewContext(ctx, tc))

	mod.historyUI().History(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("expected status %d, got %d", http.StatusOK, w.Code)
	}
	if !strings.Contains(w.Header().Get("Content-Type"), "text/csv") {
		t.Errorf("expected CSV Content-Type, got %s", w.Header().Get("Content-Type"))
	}
}

func TestHistory_TableRendersSavedColumns(t *testing.T) {
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatalf("NewModuleForTest: %v", err)
	}
	if insertErr := mod.Insert(ctx, &NodeHistory{
		OccurredAt: time.Now(),
		Hostname:   "render-test-node",
		EventType:  SEEN,
		Tags:       map[string]string{"diagnostic-code": "detail-marker"},
	}); insertErr != nil {
		t.Fatalf("Insert: %v", insertErr)
	}
	preferenceStore, err := userpreference.NewStore(mod.pool)
	if err != nil {
		t.Fatal(err)
	}

	render := func(target string) string {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r = r.WithContext(tenant.NewContext(r.Context(), &tenant.TenantContext{Datacenter: "test"}))
		handler, err := userpreference.WithStore(http.HandlerFunc(mod.historyUI().History), preferenceStore)
		if err != nil {
			t.Fatal(err)
		}
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d: %s", target, w.Code, w.Body.String())
		}
		return w.Body.String()
	}

	defaultBody := render("/breakfix/history")
	if !strings.Contains(defaultBody, `data-col-toggle="tag_diagnostic_code"`) {
		t.Error("default History table does not expose the tag column in its column chooser")
	}
	if strings.Contains(defaultBody, `data-col-id="tag_diagnostic_code"`) {
		t.Error("default History table rendered a hidden tag column")
	}

	if err := preferenceStore.Save(ctx, store.DefaultUser, "table", "node-history", userpreference.Document{
		Value: []byte(`{"formatVersion":1,"columns":{"tag_diagnostic_code":{"visible":true}}}`), Revision: 1,
	}); err != nil {
		t.Fatalf("Save table preferences: %v", err)
	}

	selectedBody := render("/breakfix/history")
	if !strings.Contains(selectedBody, `data-col-id="tag_diagnostic_code"`) || !strings.Contains(selectedBody, "detail-marker") {
		t.Error("History table did not render the selected tag column")
	}
}

func TestHistory_EventTypeMetadataIncludesRepair(t *testing.T) {
	found := false
	for _, eventType := range AllEventTypes {
		if eventType == REPAIR {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected AllEventTypes to include %s", REPAIR)
	}

	if color := GetEventTypeBadgeColor(REPAIR); color != "yellow-nova" {
		t.Fatalf("expected REPAIR badge color to be yellow-nova, got %s", color)
	}

	infoList := GetEventTypeInfoList()
	found = false
	for _, info := range infoList {
		if info.Name == REPAIR {
			found = true
			if info.Color != "yellow-nova" {
				t.Fatalf("expected REPAIR info color yellow-nova, got %s", info.Color)
			}
			break
		}
	}
	if !found {
		t.Fatalf("expected GetEventTypeInfoList to include %s", REPAIR)
	}
}

func TestHistory_KnownHosts(t *testing.T) {
	ctx := t.Context()
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}

	baseTime := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	err = mod.BatchInsert(ctx, []*NodeHistory{
		// node-a: SEEN, then later UNSEEN — should NOT be known
		{OccurredAt: baseTime, Hostname: "node-a", ClusterID: "c1", WorkflowID: "wf-a", EventType: SEEN},
		{OccurredAt: baseTime.Add(time.Hour), Hostname: "node-a", ClusterID: "c1", WorkflowID: "wf-a", EventType: UNSEEN},
		// node-b: SEEN only — should be known
		{OccurredAt: baseTime, Hostname: "node-b", ClusterID: "c1", WorkflowID: "wf-b", EventType: SEEN},
		// node-c: UNSEEN then SEEN again — should be known
		{OccurredAt: baseTime, Hostname: "node-c", ClusterID: "c1", WorkflowID: "wf-c", EventType: SEEN},
		{OccurredAt: baseTime.Add(time.Hour), Hostname: "node-c", ClusterID: "c1", WorkflowID: "wf-c", EventType: UNSEEN},
		{OccurredAt: baseTime.Add(2 * time.Hour), Hostname: "node-c", ClusterID: "c1", WorkflowID: "wf-c", EventType: SEEN},
	})
	if err != nil {
		t.Fatal(err)
	}

	hosts, err := mod.KnownHosts(ctx, "")
	if err != nil {
		t.Fatal(err)
	}

	known := map[string]bool{}
	for _, h := range hosts {
		known[h] = true
	}
	if known["node-a"] {
		t.Error("node-a should not be known (UNSEEN after SEEN)")
	}
	if !known["node-b"] {
		t.Error("node-b should be known (SEEN, never UNSEEN)")
	}
	if !known["node-c"] {
		t.Error("node-c should be known (re-SEEN after UNSEEN)")
	}
	if known["nonexistent"] {
		t.Error("nonexistent should not be known")
	}
}

func TestHistory_TableDefersClosedDetails(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	if err := mod.BatchInsert(t.Context(), []*NodeHistory{{
		Hostname: "deferred-history-node", EventType: DIAGNOSED,
		OccurredAt: time.Now(), Tags: map[string]string{"reason": "deferred-history-marker"},
	}}); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mod.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	handler := routertest.WithContext("test", "#76b900", staticurl.NoopProvider(), mux)
	for _, expanded := range []bool{false, true} {
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/breakfix/history?filter_hostname=deferred-history-node&toggle_all=%t", expanded), nil)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", recorder.Code, recorder.Body.String())
		}
		body := recorder.Body.String()
		if !strings.Contains(body, "deferred-history-marker") {
			t.Error("History response lost tag details")
		}
		if got := strings.Contains(body, `<template data-role="subrow-template">`); got == expanded {
			t.Errorf("expanded=%v: inert template present = %v", expanded, got)
		}
	}
}

func TestHistoryLegacyUIRedirects(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mod.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	for _, tt := range []struct{ old, target string }{
		{"/history", "/breakfix/history"},
		{"/history/analytics", "/breakfix/analytics"},
	} {
		for _, query := range []string{"?tenant=tenant-a&filter_hostname=node%5B001-003%5D&format=csv", "?group_by=event_type&page=2"} {
			req := httptest.NewRequest(http.MethodGet, tt.old+query, nil)
			req = req.WithContext(tenant.NewContext(req.Context(), &tenant.TenantContext{TenantID: "tenant-b"}))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusMovedPermanently {
				t.Fatalf("GET %s returned %d", req.URL, rec.Code)
			}
			location, err := url.Parse(rec.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			wantQuery := req.URL.Query()
			if wantQuery.Get("tenant") == "" {
				wantQuery.Set("tenant", "tenant-b")
			}
			if location.Path != tt.target || location.Query().Encode() != wantQuery.Encode() {
				t.Fatalf("redirect=%s, want %s?%s", location, tt.target, wantQuery.Encode())
			}
		}
	}
	nav := mod.RegisterUI()
	if nav.ModuleName != "history" {
		t.Fatalf("navigation owner=%q", nav.ModuleName)
	}
	for _, item := range nav.NavItems[0].Children {
		if !strings.HasPrefix(item.Path, "/breakfix/") {
			t.Errorf("navigation still targets %s", item.Path)
		}
	}
}

type deniedHistoryUIAuthorizer struct{ scope string }

func (a *deniedHistoryUIAuthorizer) IsEnforced() bool { return true }
func (a *deniedHistoryUIAuthorizer) Authorize(_ context.Context, scope string) error {
	a.scope = scope
	return &authz.ForbiddenError{Scope: scope}
}

func TestHistoryUIRequiresNodeView(t *testing.T) {
	// Authorization must apply before either a redirect or a destination handler runs.
	mod := &Module{}
	authorizer := &deniedHistoryUIAuthorizer{}
	mux := http.NewServeMux()
	mod.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authorizer))
	for _, path := range []string{"/history", "/history/analytics", "/breakfix/history", "/breakfix/analytics"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || authorizer.scope != rbac.ScopeNodeView || rec.Header().Get("Location") != "" {
			t.Fatalf("GET %s: status=%d scope=%q redirect=%q", path, rec.Code, authorizer.scope, rec.Header().Get("Location"))
		}
	}
}
