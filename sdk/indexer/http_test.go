// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package indexer

import (
	"net/http"
	"testing"
	"time"
)

type mockRun struct {
	lastAnalyzedAt   *time.Time
	indexingError    *string
	indexingRetries  int
	status           string
	completedAt      *time.Time
	indexedByVersion int
}

func (m *mockRun) GetLastAnalyzedAt() *time.Time { return m.lastAnalyzedAt }
func (m *mockRun) GetIndexingError() *string     { return m.indexingError }
func (m *mockRun) GetIndexingRetries() int       { return m.indexingRetries }
func (m *mockRun) GetStatus() string             { return m.status }
func (m *mockRun) GetCompletedAt() *time.Time    { return m.completedAt }
func (m *mockRun) GetIndexedByVersion() int      { return m.indexedByVersion }

func TestGetAnalysisStatus(t *testing.T) {
	now := time.Now()
	errStr := "some error"

	tests := []struct {
		name string
		run  IndexedRun
		want string
	}{
		{"analyzed", &mockRun{lastAnalyzedAt: &now}, "analyzed"},
		{"pending_no_error", &mockRun{}, "pending"},
		{"pending_will_retry", &mockRun{indexingError: &errStr, indexingRetries: 0}, "pending"},
		{"error_max_retries", &mockRun{indexingError: &errStr, indexingRetries: MaxRetryAttempts}, "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := GetAnalysisStatus(tt.run); got != tt.want {
				t.Errorf("GetAnalysisStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestShouldReindex(t *testing.T) {
	now := time.Now()
	past := now.Add(-time.Hour)
	errStr := "err"

	tests := []struct {
		name string
		run  IndexedRun
		want bool
	}{
		{"never_analyzed", &mockRun{status: "COMPLETED"}, true},
		{"running", &mockRun{lastAnalyzedAt: &now, status: "RUNNING"}, true},
		{"retryable_error", &mockRun{lastAnalyzedAt: &now, status: "FAILED", indexingError: &errStr, indexingRetries: 0}, true},
		{"old_version", &mockRun{lastAnalyzedAt: &now, status: "COMPLETED", indexedByVersion: IndexerVersion - 1}, true},
		{"completed_after_analysis", &mockRun{lastAnalyzedAt: &past, status: "COMPLETED", completedAt: &now, indexedByVersion: IndexerVersion}, true},
		{"fully_indexed", &mockRun{lastAnalyzedAt: &now, status: "COMPLETED", completedAt: &past, indexedByVersion: IndexerVersion}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShouldReindex(tt.run); got != tt.want {
				t.Errorf("ShouldReindex() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParsePagination(t *testing.T) {
	tests := []struct {
		name         string
		query        string
		defaultSize  int
		wantPage     int
		wantPageSize int
	}{
		{"defaults", "", 50, 1, 50},
		{"explicit", "?page=3&page_size=25", 50, 3, 25},
		{"negative_page", "?page=-1", 50, 1, 50},
		{"oversized", "?page_size=9999", 50, 1, 50},
		{"zero_page_size", "?page_size=0", 50, 1, 50},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := http.NewRequest("GET", "/test"+tt.query, nil)
			page, pageSize := ParsePagination(r, tt.defaultSize)
			if page != tt.wantPage {
				t.Errorf("page = %d, want %d", page, tt.wantPage)
			}
			if pageSize != tt.wantPageSize {
				t.Errorf("pageSize = %d, want %d", pageSize, tt.wantPageSize)
			}
		})
	}
}

func TestBuildSafeOrderByClause(t *testing.T) {
	valid := map[string]bool{"started_at": true, "status": true}

	tests := []struct {
		name, prefix, sortBy, sortOrder, want string
	}{
		{"valid_asc", "", "status", "asc", " ORDER BY status ASC"},
		{"valid_desc", "r.", "started_at", "DESC", " ORDER BY r.started_at DESC"},
		{"invalid_column_defaults", "", "injected", "asc", " ORDER BY created_at ASC"},
		{"empty_defaults_desc", "", "", "", " ORDER BY created_at DESC"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BuildSafeOrderByClause(tt.prefix, tt.sortBy, tt.sortOrder, valid)
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAppendAnalysisStatusCondition(t *testing.T) {
	tests := []struct {
		name, status string
		wantLen      int
	}{
		{"analyzed", "analyzed", 1},
		{"pending", "pending", 1},
		{"error", "error", 1},
		{"empty_noop", "", 0},
		{"unknown_noop", "bogus", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := AppendAnalysisStatusCondition(nil, tt.status)
			if len(got) != tt.wantLen {
				t.Errorf("len = %d, want %d", len(got), tt.wantLen)
			}
		})
	}
}
