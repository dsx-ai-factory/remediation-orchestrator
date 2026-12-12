// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
)

func TestValidateQueryParams(t *testing.T) {
	allowed := []string{"page", "page_size", "child_run_id"}
	// A variadic call shares the caller's backing array; the helper must not sort it.
	original := slices.Clone(allowed)

	tests := []struct {
		name      string
		query     string
		wantInErr string
	}{
		{name: "all recognised", query: "page=2&page_size=25&child_run_id=abc"},
		{name: "global tenant selector", query: "tenant=some-tenant&page=2"},
		{name: "global tenant selector left blank", query: "tenant=&page=2"},
		{name: "nothing supplied", query: ""},
		{name: "a filter renamed out from under the caller", query: "run_id=abc", wantInErr: `unknown query parameter(s): run_id`},
		{name: "underscore dropped", query: "pagesize=5", wantInErr: `unknown query parameter(s): pagesize`},
		{name: "filter supplied blank", query: "child_run_id=", wantInErr: `empty query parameter(s): child_run_id`},
		{name: "filter supplied as whitespace", query: "child_run_id=%20", wantInErr: `empty query parameter(s): child_run_id`},
		{name: "blank repeated with a value", query: "child_run_id=&child_run_id=abc", wantInErr: `empty query parameter(s): child_run_id`},
		{name: "several at once", query: "zeta=1&alpha=2", wantInErr: `unknown query parameter(s): alpha, zeta`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := url.ParseQuery(tt.query)
			if err != nil {
				t.Fatalf("ParseQuery(%q): %v", tt.query, err)
			}

			err = validateQueryParams(query, allowed...)

			if !slices.Equal(allowed, original) {
				t.Errorf("allowed = %v, want %v left unchanged", allowed, original)
			}

			if tt.wantInErr == "" {
				if err != nil {
					t.Fatalf("validateQueryParams(%q) = %v, want nil", tt.query, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validateQueryParams(%q) = nil, want an error", tt.query)
			}
			if !strings.Contains(err.Error(), tt.wantInErr) {
				t.Errorf("error = %q, want it to mention %q", err, tt.wantInErr)
			}
			if strings.Contains(tt.wantInErr, "unknown") &&
				!strings.Contains(err.Error(), "child_run_id, page, page_size") {
				t.Errorf("error = %q, want it to list the accepted parameters", err)
			}
		})
	}
}

func TestReportQueryError(t *testing.T) {
	long := strings.Repeat("k", 100)
	tests := []struct {
		name, query, want string
	}{
		{name: "valid", query: "run_id=abc&tenant=demo"},
		{name: "unknown", query: "page=1", want: `unsupported query parameter "page"`},
		{name: "several unknown name the first", query: "zeta=1&alpha=2", want: `unsupported query parameter "alpha"`},
		{name: "unknown wins over empty", query: "run_id=&page=1", want: `unsupported query parameter "page"`},
		{name: "empty", query: "run_id=", want: `empty query parameter "run_id"`},
		{name: "quote escaped", query: `a%22b=1`, want: `unsupported query parameter "a\"b"`},
		{name: "long key truncated", query: long + "=1", want: `unsupported query parameter "` + long[:64] + `"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := url.ParseQuery(tt.query)
			if err != nil {
				t.Fatalf("ParseQuery(%q): %v", tt.query, err)
			}
			apiErr := reportQueryError(query, "run_id")
			if tt.want == "" {
				if apiErr != nil {
					t.Fatalf("reportQueryError(%q) = %+v, want nil", tt.query, apiErr)
				}
				return
			}
			if apiErr == nil {
				t.Fatalf("reportQueryError(%q) = nil, want %q", tt.query, tt.want)
			}
			if apiErr.Status != http.StatusBadRequest || apiErr.Message != tt.want {
				t.Errorf("reportQueryError(%q) = %d %q, want 400 %q", tt.query, apiErr.Status, apiErr.Message, tt.want)
			}
			if apiErr.Cause == nil || apiErr.LogMessage == "" {
				t.Errorf("reportQueryError(%q) dropped the private cause or log message: %+v", tt.query, apiErr)
			}
		})
	}
}

func TestHasMorePages(t *testing.T) {
	const maxPage = results.MaxPage

	tests := []struct {
		name                            string
		page, pageSize, returned, total int
		want                            bool
	}{
		{name: "first of three", page: 1, pageSize: 100, returned: 100, total: 250, want: true},
		{name: "last page is short", page: 2, pageSize: 100, returned: 50, total: 150, want: false},
		{name: "last page is exactly full", page: 2, pageSize: 100, returned: 100, total: 200, want: false},
		{name: "single page holds everything", page: 1, pageSize: 100, returned: 12, total: 12, want: false},
		{name: "empty result", page: 1, pageSize: 100, returned: 0, total: 0, want: false},
		{name: "page past the end", page: 3, pageSize: 100, returned: 0, total: 150, want: false},
		{name: "page before maximum", page: maxPage - 1, pageSize: 100, returned: 100, total: maxPage * 100, want: true},
		{name: "maximum accepted page", page: maxPage, pageSize: 100, returned: 100, total: maxPage*100 + 1, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasMorePages(tt.page, tt.pageSize, tt.returned, tt.total, maxPage); got != tt.want {
				t.Errorf("hasMorePages(%d, %d, %d, %d, %d) = %v, want %v",
					tt.page, tt.pageSize, tt.returned, tt.total, maxPage, got, tt.want)
			}
		})
	}
}
