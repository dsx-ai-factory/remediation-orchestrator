// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundleapi

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGenerationETag(t *testing.T) {
	recorder := httptest.NewRecorder()
	SetGenerationETag(recorder, 42)
	if got, want := recorder.Header().Get("ETag"), `"script-bundle-generation-42"`; got != want {
		t.Fatalf("ETag = %q, want %q", got, want)
	}
}

func TestIfMatchGeneration(t *testing.T) {
	tests := []struct {
		name       string
		values     []string
		want       int64
		wantStatus int
		wantCode   ErrorCode
	}{
		{name: "valid", values: []string{`"script-bundle-generation-42"`}, want: 42},
		{
			name:   "maximum generation",
			values: []string{GenerationETag(math.MaxInt64)},
			want:   math.MaxInt64,
		},
		{
			name:       "missing",
			wantStatus: http.StatusPreconditionRequired,
			wantCode:   ErrorCodePreconditionRequired,
		},
		{
			name:       "weak",
			values:     []string{`W/"script-bundle-generation-42"`},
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
			values:     []string{`"script-bundle-generation-41", "script-bundle-generation-42"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "multiple headers",
			values:     []string{`"script-bundle-generation-41"`, `"script-bundle-generation-42"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "non-canonical leading zero",
			values:     []string{`"script-bundle-generation-042"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "generation overflow",
			values:     []string{`"script-bundle-generation-9223372036854775808"`},
			wantStatus: http.StatusBadRequest,
			wantCode:   ErrorCodeInvalidIfMatch,
		},
		{
			name:       "negative generation",
			values:     []string{`"script-bundle-generation--1"`},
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
			got, apiErr := IfMatchGeneration(request)
			if tt.wantStatus == 0 {
				if apiErr != nil {
					t.Fatalf("IfMatchGeneration() error = %v", apiErr)
				}
				if got != tt.want {
					t.Fatalf("IfMatchGeneration() = %d, want %d", got, tt.want)
				}
				return
			}
			if apiErr == nil || apiErr.Status != tt.wantStatus || apiErr.Code != tt.wantCode {
				t.Fatalf("IfMatchGeneration() error = %+v, want status %d code %q", apiErr, tt.wantStatus, tt.wantCode)
			}
		})
	}
}
