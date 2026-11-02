// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenantapi

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testPrefix = "test-version-"

func TestStrongETag(t *testing.T) {
	if got, want := StrongETag(testPrefix, 42), `"test-version-42"`; got != want {
		t.Fatalf("StrongETag() = %q, want %q", got, want)
	}
}

func TestIfMatch(t *testing.T) {
	tests := []struct {
		name       string
		values     []string
		want       int64
		wantStatus int
		wantCode   ErrorCode
	}{
		{name: "valid", values: []string{`"test-version-42"`}, want: 42},
		{
			name:   "maximum version",
			values: []string{StrongETag(testPrefix, math.MaxInt64)},
			want:   math.MaxInt64,
		},
		{
			name:       "missing",
			wantStatus: http.StatusPreconditionRequired,
			wantCode:   ErrorCodePreconditionRequired,
		},
		{
			name:       "weak",
			values:     []string{`W/"test-version-42"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "wildcard",
			values:     []string{"*"},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "list",
			values:     []string{`"test-version-41", "test-version-42"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "multiple headers",
			values:     []string{`"test-version-41"`, `"test-version-42"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "non-canonical leading zero",
			values:     []string{`"test-version-042"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "version overflow",
			values:     []string{`"test-version-9223372036854775808"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "negative version",
			values:     []string{`"test-version--1"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPut, "/bundle", nil)
			for _, value := range tt.values {
				request.Header.Add("If-Match", value)
			}
			got, apiErr := IfMatch(request, testPrefix, "test version")
			if tt.wantStatus == 0 {
				if apiErr != nil {
					t.Fatalf("IfMatch() error = %v", apiErr)
				}
				if got != tt.want {
					t.Fatalf("IfMatch() = %d, want %d", got, tt.want)
				}
				return
			}
			if apiErr == nil || apiErr.Status != tt.wantStatus || apiErr.Code != tt.wantCode {
				t.Fatalf("IfMatch() error = %+v, want status %d code %q", apiErr, tt.wantStatus, tt.wantCode)
			}
		})
	}
}

func TestIfMatchNamesTheSubjectInErrors(t *testing.T) {
	request := httptest.NewRequest(http.MethodPut, "/thing", nil)
	if _, apiErr := IfMatch(request, testPrefix, "test version"); apiErr == nil || !strings.Contains(apiErr.Message, "test version") {
		t.Fatalf("IfMatch() error = %+v, want a message naming the test version", apiErr)
	}
}
