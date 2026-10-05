// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package oidclogin

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestDexProxy(t *testing.T) {
	tests := []struct {
		name      string
		handler   http.HandlerFunc
		reqURL    string
		wantCode  int
		wantLoc   string
		wantBody  string
		noBackend bool
	}{
		{
			name: "normal request proxied",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("proxied"))
			},
			reqURL:   "/auth/dex/something",
			wantCode: http.StatusOK,
			wantBody: "proxied",
		},
		{
			name:      "callback with error_description redirects",
			reqURL:    "/auth/dex/callback?error=access_denied&error_description=User+denied+access",
			wantCode:  http.StatusFound,
			wantLoc:   "/login?error=User+denied+access",
			noBackend: true,
		},
		{
			name:      "callback with error only redirects",
			reqURL:    "/auth/dex/callback?error=server_error",
			wantCode:  http.StatusFound,
			wantLoc:   "/login?error=server_error",
			noBackend: true,
		},
		{
			name: "backend error redirects to login",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte("<html>Dex error page</html>"))
			},
			reqURL:   "/auth/dex/auth?client_id=bad",
			wantCode: http.StatusFound,
			wantLoc:  "/login?error=Authentication+service+error",
		},
		{
			name: "callback with code proxied",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				w.Write([]byte("code exchange"))
			},
			reqURL:   "/auth/dex/callback?code=abc123&state=xyz",
			wantCode: http.StatusOK,
			wantBody: "code exchange",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := tt.handler
			if handler == nil && tt.noBackend {
				handler = func(w http.ResponseWriter, r *http.Request) {
					t.Error("backend should not be called")
				}
			}
			backend := httptest.NewServer(handler)
			defer backend.Close()

			backendURL, _ := url.Parse(backend.URL)
			proxy := NewDexProxy(backendURL, "/login")

			r := httptest.NewRequest(http.MethodGet, tt.reqURL, nil)
			w := httptest.NewRecorder()
			proxy.ServeHTTP(w, r)

			if w.Code != tt.wantCode {
				t.Errorf("status = %d, want %d", w.Code, tt.wantCode)
			}
			if tt.wantLoc != "" {
				if got := w.Header().Get("Location"); got != tt.wantLoc {
					t.Errorf("Location = %q, want %q", got, tt.wantLoc)
				}
			}
			if tt.wantBody != "" {
				body, _ := io.ReadAll(w.Result().Body)
				if string(body) != tt.wantBody {
					t.Errorf("body = %q, want %q", string(body), tt.wantBody)
				}
			}
		})
	}
}
