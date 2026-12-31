// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse/httpresponsetest"
)

func TestAPINodeHealthHistory(t *testing.T) {
	const path = "/api/v1/screen-test/node-health-history"

	recordsFrom := func(firstID int64, n int) []*results.NodeHealthHistory {
		records := make([]*results.NodeHealthHistory, n)
		for i := range records {
			records[i] = &results.NodeHealthHistory{ID: firstID + int64(i), DatacenterNodeID: "SN-1", Health: results.NodeHealthPassed}
		}
		return records
	}
	decode := func(t *testing.T, rec *httptest.ResponseRecorder) results.NodeHealthHistoryResponse {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
		}
		var page results.NodeHealthHistoryResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode body %q: %v", rec.Body.String(), err)
		}
		return page
	}

	t.Run("paging", func(t *testing.T) {
		tests := []struct {
			name             string
			target           string
			stored           int
			wantOffset       int64
			wantLimit        int
			wantRecords      int
			wantNextOffsetID int64
			wantHasMore      bool
		}{
			{name: "full page with more records", target: path + "?offsetId=10&limit=3", stored: 4, wantOffset: 10, wantLimit: 4, wantRecords: 3, wantNextOffsetID: 13, wantHasMore: true},
			{name: "a page of exactly limit records is the last page", target: path + "?offsetId=10&limit=3", stored: 3, wantOffset: 10, wantLimit: 4, wantRecords: 3, wantNextOffsetID: 13},
			{name: "empty page keeps the offset", target: path + "?offsetId=10", stored: 0, wantOffset: 10, wantLimit: 101, wantNextOffsetID: 10},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				var gotOffset int64
				var gotLimit int
				m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
					getNodeHealthHistoryFn: func(offsetID int64, limit int) ([]*results.NodeHealthHistory, error) {
						gotOffset, gotLimit = offsetID, limit
						if tt.stored == 0 {
							return nil, nil
						}
						return recordsFrom(offsetID+1, tt.stored), nil
					},
				}}
				page := decode(t, serveRunArtifacts(m, tt.target))
				if gotOffset != tt.wantOffset || gotLimit != tt.wantLimit {
					t.Errorf("store called with offset %d, limit %d, want %d, %d", gotOffset, gotLimit, tt.wantOffset, tt.wantLimit)
				}
				if page.Data == nil || len(page.Data) != tt.wantRecords {
					t.Errorf("data = %v, want %d records", page.Data, tt.wantRecords)
				}
				if page.NextOffsetID != tt.wantNextOffsetID || page.HasMore != tt.wantHasMore {
					t.Errorf("next_offset_id = %d, has_more = %t, want %d, %t", page.NextOffsetID, page.HasMore, tt.wantNextOffsetID, tt.wantHasMore)
				}
			})
		}
	})

	t.Run("invalid parameters return 400", func(t *testing.T) {
		tests := []struct {
			query       string
			wantMessage string
		}{
			{query: "?offsetId=-1", wantMessage: "invalid offsetId: must be a non-negative integer"},
			{query: "?offsetId=abc", wantMessage: "invalid offsetId: must be a non-negative integer"},
			{query: "?limit=0", wantMessage: "invalid limit: must be at least 1"},
			{query: "?limit=1001", wantMessage: "invalid limit: 1001 exceeds the maximum of 1000"},
		}
		m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
			getNodeHealthHistoryFn: func(int64, int) ([]*results.NodeHealthHistory, error) {
				t.Error("store queried for an invalid request")
				return nil, nil
			},
		}}
		for _, tt := range tests {
			t.Run(tt.query, func(t *testing.T) {
				rec := httpresponsetest.Serve(t, runArtifactsMux(m), httptest.NewRequest(http.MethodGet, path+tt.query, nil), "")
				httpresponsetest.AssertError(t, rec, http.StatusBadRequest, tt.wantMessage, "", false)
			})
		}
		rec := serveRunArtifacts(m, path+"?offset_id=1")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("unknown parameter: status = %d, want 400", rec.Code)
		}
	})

	t.Run("malformed query string returns 400 without the cause", func(t *testing.T) {
		logger, logs := httpresponsetest.NewLogger(t)
		m := &Module{logger: logger, resultsStore: &stubResultsStore{
			getNodeHealthHistoryFn: func(int64, int) ([]*results.NodeHealthHistory, error) {
				t.Error("store queried for a malformed query string")
				return nil, nil
			},
		}}
		mark := logs.Mark()
		rec := httpresponsetest.Serve(t, runArtifactsMux(m), httptest.NewRequest(http.MethodGet, path+"?offsetId=%ZZ", nil), "")
		httpresponsetest.AssertError(t, rec, http.StatusBadRequest, "invalid query string", "", false)
		httpresponsetest.AssertPrivate(t, logs, mark, "invalid URL escape", rec.Body.String())
	})

	t.Run("store failure returns 500 without the cause", func(t *testing.T) {
		m := &Module{logger: slogt.New(t), resultsStore: &stubResultsStore{
			getNodeHealthHistoryFn: func(int64, int) ([]*results.NodeHealthHistory, error) {
				return nil, errors.New("connection reset")
			},
		}}
		rec := httpresponsetest.Serve(t, runArtifactsMux(m), httptest.NewRequest(http.MethodGet, path, nil), "")
		httpresponsetest.AssertError(t, rec, http.StatusInternalServerError, "failed to query node health history", "", false)
	})

	t.Run("no results store returns 503", func(t *testing.T) {
		m := &Module{logger: slogt.New(t)}
		if rec := serveRunArtifacts(m, path); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("status = %d, want 503", rec.Code)
		}
	})
}
