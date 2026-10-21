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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type decodeFixture struct {
	Name string `json:"name"`
}

func TestDecodeJSONBody(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		contentType string
		maxBytes    int64
		want        decodeFixture
		wantStatus  int
		wantCode    ErrorCode
		streamed    bool
	}{
		{
			name:        "valid JSON",
			content:     `{"name":"operator-scripts"}`,
			contentType: MediaType,
			maxBytes:    128,
			want:        decodeFixture{Name: "operator-scripts"},
		},
		{
			name:        "body limit is not configured",
			content:     `{"name":"operator-scripts"}`,
			contentType: MediaType,
			maxBytes:    0,
			wantStatus:  http.StatusInternalServerError,
			wantCode:    ErrorCodeInternal,
		},
		{
			name:        "vendor media type is rejected",
			content:     `{"name":"operator-scripts"}`,
			contentType: "application/vnd.maestro.bundle.v1+json",
			maxBytes:    128,
			wantStatus:  http.StatusUnsupportedMediaType,
			wantCode:    ErrorCodeUnsupportedMediaType,
		},
		{
			name:        "UTF-8 media type parameter is accepted",
			content:     `{"name":"operator-scripts"}`,
			contentType: MediaType + "; charset=utf-8",
			maxBytes:    128,
			want:        decodeFixture{Name: "operator-scripts"},
		},
		{
			name:        "non-UTF-8 media type parameter is rejected",
			content:     `{"name":"operator-scripts"}`,
			contentType: MediaType + "; charset=iso-8859-1",
			maxBytes:    128,
			wantStatus:  http.StatusUnsupportedMediaType,
			wantCode:    ErrorCodeUnsupportedMediaType,
		},
		{
			name:        "body over limit",
			content:     `{"name":"operator-scripts"}`,
			contentType: MediaType,
			maxBytes:    4,
			wantStatus:  http.StatusRequestEntityTooLarge,
			wantCode:    ErrorCodeRequestTooLarge,
		},
		{
			name:        "streamed body over limit",
			content:     `{"name":"operator-scripts"}`,
			contentType: MediaType,
			maxBytes:    4,
			wantStatus:  http.StatusRequestEntityTooLarge,
			wantCode:    ErrorCodeRequestTooLarge,
			streamed:    true,
		},
		{
			name:        "invalid UTF-8",
			content:     "{\"name\":\"\xff\"}",
			contentType: MediaType,
			maxBytes:    128,
			wantStatus:  http.StatusBadRequest,
			wantCode:    ErrorCodeInvalidJSON,
		},
		{
			name:        "unknown field",
			content:     `{"name":"operator-scripts","unknown":true}`,
			contentType: MediaType,
			maxBytes:    128,
			wantStatus:  http.StatusBadRequest,
			wantCode:    ErrorCodeInvalidJSON,
		},
		{
			name:        "multiple JSON values",
			content:     `{"name":"operator-scripts"} {"name":"secondary"}`,
			contentType: MediaType,
			maxBytes:    128,
			wantStatus:  http.StatusBadRequest,
			wantCode:    ErrorCodeInvalidJSON,
		},
		{
			name:        "empty body",
			contentType: MediaType,
			maxBytes:    128,
			wantStatus:  http.StatusBadRequest,
			wantCode:    ErrorCodeInvalidJSON,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPut, "/bundle", strings.NewReader(tt.content))
			if tt.streamed {
				request.ContentLength = -1
			}
			if tt.contentType != "" {
				request.Header.Set("Content-Type", tt.contentType)
			}
			recorder := httptest.NewRecorder()
			var got decodeFixture
			apiErr := DecodeJSONBody(recorder, request, tt.maxBytes, &got)
			if tt.wantStatus == 0 {
				if apiErr != nil {
					t.Fatalf("DecodeJSONBody() error = %v", apiErr)
				}
				if got != tt.want {
					t.Fatalf("decoded = %+v, want %+v", got, tt.want)
				}
				return
			}
			if apiErr == nil {
				t.Fatal("DecodeJSONBody() error = nil")
			}
			if apiErr.Status != tt.wantStatus || apiErr.Code != tt.wantCode {
				t.Fatalf("DecodeJSONBody() error = %+v, want status %d code %q", apiErr, tt.wantStatus, tt.wantCode)
			}
		})
	}
}

func TestWriteErrorUsesEnvelopeAndMediaType(t *testing.T) {
	recorder := httptest.NewRecorder()
	WriteError(recorder, &APIError{
		Status:  http.StatusBadRequest,
		Code:    ErrorCodeInvalidJSON,
		Message: "invalid JSON",
	})

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
	}
	if got := recorder.Header().Get("Content-Type"); got != MediaType {
		t.Fatalf("Content-Type = %q, want %q", got, MediaType)
	}
	want := `{"error":{"code":"invalid_json","message":"invalid JSON"}}` + "\n"
	if got := recorder.Body.String(); got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}
