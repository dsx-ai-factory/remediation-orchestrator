// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"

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

func TestAPIErrorResponse(t *testing.T) {
	for _, tc := range []struct {
		name, logMessage, wantLevel string
		level                       slog.Leveler
		plainError                  bool
	}{
		{name: "no message skips logging", level: slog.LevelWarn},
		{name: "unclassified error logs generic 500", plainError: true, wantLevel: "ERROR"},
		{name: "omitted level defaults to error", logMessage: "upstream request failed", wantLevel: "ERROR"},
		{name: "explicit level", logMessage: "upstream request failed", level: slog.LevelWarn, wantLevel: "WARN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			logHandler := func(w io.Writer) slog.Handler {
				return slog.NewJSONHandler(io.MultiWriter(w, &logs), nil)
			}
			m := &Module{logger: slogt.New(t, slogt.Factory(logHandler))}
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/report", nil)
			m.appHandler(func(http.ResponseWriter, *http.Request) error {
				if tc.plainError {
					return errors.New("private upstream detail")
				}
				return &apiError{
					httpStatus: http.StatusBadGateway,
					message:    "Could not read the report.",
					cause:      errors.New("private upstream detail"),
					logMessage: tc.logMessage,
					logLevel:   tc.level,
					logAttrs:   []any{"summary_id", 42},
				}
			}).ServeHTTP(recorder, request)
			wantStatus, wantBody := http.StatusBadGateway, "Could not read the report.\n"
			if tc.plainError {
				wantStatus, wantBody = http.StatusInternalServerError, "Internal Server Error\n"
			}
			if recorder.Code != wantStatus || recorder.Body.String() != wantBody {
				t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
			}
			if tc.wantLevel == "" {
				if logs.Len() != 0 {
					t.Fatalf("unexpected log: %s", &logs)
				}
				return
			}
			var entry map[string]any
			if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
				t.Fatal(err)
			}
			if tc.plainError {
				if entry["level"] != "ERROR" || entry["msg"] != "unhandled API error" || entry["error"] != "private upstream detail" {
					t.Fatalf("unexpected log: %s", &logs)
				}
				return
			}
			if entry["level"] != tc.wantLevel || entry["msg"] != "upstream request failed" ||
				entry["status"] != float64(http.StatusBadGateway) || entry["error"] != "private upstream detail" ||
				entry["summary_id"] != float64(42) {
				t.Errorf("unexpected log: %s", &logs)
			}
		})
	}
}
