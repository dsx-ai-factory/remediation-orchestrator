// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bcmsim

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPowerOnMiniSlurmNode(t *testing.T) {
	sim := New()

	before, err := sim.GetNodeStatus("worker-1")
	if err != nil {
		t.Fatalf("get initial node status: %v", err)
	}
	if got := before.Status.Status; got != BcmNodeStatusDown {
		t.Fatalf("initial status = %q, want %q", got, BcmNodeStatusDown)
	}

	node, err := sim.GetNode("worker-1")
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	body, err := json.Marshal(map[string]any{
		"service": "cmdevice",
		"call":    "powerOperation",
		"args": []any{map[string]any{
			"devices":   []string{node.UUID},
			"operation": "on",
		}},
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/json", strings.NewReader(string(body)))
	res := httptest.NewRecorder()
	sim.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body = %q", res.Code, http.StatusOK, res.Body.String())
	}

	after, err := sim.GetNodeStatus("worker-1")
	if err != nil {
		t.Fatalf("get final node status: %v", err)
	}
	if got := after.Status.Status; got != "UP" {
		t.Errorf("final status = %q, want UP", got)
	}
	if got := after.Uptime; got != 1 {
		t.Errorf("uptime = %d, want 1", got)
	}
}

func TestServeHTTP(t *testing.T) {
	sim := New()

	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
	}{
		{
			name:       "health check",
			method:     http.MethodGet,
			path:       "/healthz",
			wantStatus: http.StatusOK,
		},
		{
			name:       "known RPC",
			method:     http.MethodPost,
			path:       "/json",
			body:       `{"service":"cmdevice","call":"getNode","args":["node0001"]}`,
			wantStatus: http.StatusOK,
		},
		{
			name:       "unknown RPC",
			method:     http.MethodPost,
			path:       "/json",
			body:       `{"service":"unknown","call":"unknown","args":[]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "get node requires an argument",
			method:     http.MethodPost,
			path:       "/json",
			body:       `{"service":"cmdevice","call":"getNode","args":[]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "get node status requires an argument",
			method:     http.MethodPost,
			path:       "/json",
			body:       `{"service":"cmgui","call":"getNodeStatus","args":[]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "get sysinfo collectors requires an argument",
			method:     http.MethodPost,
			path:       "/json",
			body:       `{"service":"cmdevice","call":"getSysInfoCollectors","args":[]}`,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "power operation requires an argument",
			method:     http.MethodPost,
			path:       "/json",
			body:       `{"service":"cmdevice","call":"powerOperation","args":[]}`,
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			res := httptest.NewRecorder()

			sim.ServeHTTP(res, req)

			if res.Code != test.wantStatus {
				t.Errorf("status = %d, want %d; body = %q", res.Code, test.wantStatus, res.Body.String())
			}
		})
	}
}

func TestFixtureReceiptsDoNotStopScheduledReads(t *testing.T) {
	f := &Fixture{simulator: New()}
	for i := 0; i < 300; i++ {
		req := httptest.NewRequest(http.MethodPost, "/json", strings.NewReader(`{"service":"cmdevice","call":"getCategories","args":[]}`))
		res := httptest.NewRecorder()
		f.ServeHTTP(res, req)
		if res.Code != 200 {
			t.Fatalf("request %d: status %d", i, res.Code)
		}
	}
	if len(f.requests) != 256 {
		t.Fatalf("receipts=%d", len(f.requests))
	}
}
