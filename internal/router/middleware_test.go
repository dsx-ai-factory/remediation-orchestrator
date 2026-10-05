// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package router

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestDemangleNVProxyPath(t *testing.T) {
	// The final handler that gets called if the middleware doesn't redirect.
	nextHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, "OK") // Use io.WriteString for clarity
	})

	// The middleware being tested.
	middleware := demangleNVProxyPath(nextHandler)

	tests := []struct {
		name             string
		inputRawPath     string // Simulate the RawPath as seen by the server
		inputRawQuery    string // Simulate the RawQuery as seen by the server
		inputHost        string
		inputScheme      string // "http" or "https"
		expectedStatus   int
		expectedLocation string // Only checked if status is a redirect
		expectedBody     string // Only checked if status is OK
	}{
		{
			name:           "Normal request - path and query",
			inputRawPath:   "/path",
			inputRawQuery:  "key=value&another=val",
			inputHost:      "example.com",
			inputScheme:    "http",
			expectedStatus: http.StatusOK,
			expectedBody:   "OK",
		},
		{
			name:           "Normal request - path only",
			inputRawPath:   "/path/to/resource",
			inputRawQuery:  "",
			inputHost:      "example.com",
			inputScheme:    "http",
			expectedStatus: http.StatusOK,
			expectedBody:   "OK",
		},
		{
			name:           "Path with standard percent encoding",
			inputRawPath:   "/path%20with%20spaces/file.txt",
			inputRawQuery:  "",
			inputHost:      "test.org",
			inputScheme:    "http",
			expectedStatus: http.StatusOK,
			expectedBody:   "OK",
		},
		{
			name:           "Path and query with standard percent encoding",
			inputRawPath:   "/path%20with%20spaces",
			inputRawQuery:  "key=value%26encoded", // %26 is &
			inputHost:      "test.org:8080",
			inputScheme:    "http",
			expectedStatus: http.StatusOK,
			expectedBody:   "OK",
		},
		{
			name:             "nvproxy mangling - basic %3F",
			inputRawPath:     "/path%3Fkey=value", // Incorrectly encoded ?
			inputRawQuery:    "",                  // Go parser sees no query
			inputHost:        "proxy.internal",
			inputScheme:      "http",
			expectedStatus:   http.StatusTemporaryRedirect,
			expectedLocation: "http://proxy.internal/path?key=value",
		},
		{
			name:             "nvproxy mangling - %3F with encoded query params",
			inputRawPath:     "/api/resource%3Fid=123%26filter=some%20value", // ? and space encoded in query
			inputRawQuery:    "",
			inputHost:        "secure.com",
			inputScheme:      "https",
			expectedStatus:   http.StatusTemporaryRedirect,
			expectedLocation: "https://secure.com/api/resource?id=123&filter=some%20value", // Note: filter value remains encoded
		},
		{
			name:             "nvproxy mangling - root path %3F",
			inputRawPath:     "/%3Fkey=value",
			inputRawQuery:    "",
			inputHost:        "localhost",
			inputScheme:      "http",
			expectedStatus:   http.StatusTemporaryRedirect,
			expectedLocation: "http://localhost/?key=value",
		},
		{
			name:             "nvproxy mangling - path ends with %3F",
			inputRawPath:     "/path/ends/here%3F",
			inputRawQuery:    "",
			inputHost:        "internal",
			inputScheme:      "https",
			expectedStatus:   http.StatusTemporaryRedirect,
			expectedLocation: "https://internal/path/ends/here",
		},
		{
			name:             "nvproxy mangling - path is just %3F",
			inputRawPath:     "/%3F",
			inputRawQuery:    "",
			inputHost:        "edge",
			inputScheme:      "http",
			expectedStatus:   http.StatusTemporaryRedirect,
			expectedLocation: "http://edge/",
		},
		{
			name:           "Double encoding %253F - should NOT redirect",
			inputRawPath:   "/path%253Fkey=value", // %25 is %, so this is path/%3Fkey=value
			inputRawQuery:  "",
			inputHost:      "double.encode",
			inputScheme:    "http",
			expectedStatus: http.StatusOK, // Does not unescape to contain '?', so no redirect
			expectedBody:   "OK",
		},
		{
			name:           "Path contains %3F but RawQuery is present - should NOT redirect",
			inputRawPath:   "/path/with%3Fdata", // Path segment legitimately contains %3F
			inputRawQuery:  "realquery=true",    // Standard parser found a query
			inputHost:      "complex.case",
			inputScheme:    "http",
			expectedStatus: http.StatusOK, // RawQuery is not empty, so middleware skips
			expectedBody:   "OK",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Simulate how the Go http server parses the request line into URL fields.
			// The key is that for the proxy issue, the mangled part is in RawPath.
			reqURL := url.URL{
				Scheme:   tt.inputScheme,
				Host:     tt.inputHost,
				Path:     "", // Path is derived from RawPath after unescaping internally by server/client
				RawPath:  tt.inputRawPath,
				RawQuery: tt.inputRawQuery,
			}

			// PathUnescape is what the server effectively uses for URL.Path
			// We need URL.Path to be set correctly if RawPath contains escapes for routing
			// but the middleware primarily checks RawPath and RawQuery.
			unescapedForPath, _ := url.PathUnescape(tt.inputRawPath)
			reqURL.Path = unescapedForPath

			req := httptest.NewRequest("GET", reqURL.String(), nil) // Method doesn't matter here
			// Crucially, overwrite the URL struct with our carefully crafted one
			req.URL = &reqURL
			// Set the Host header directly as it's used by the middleware
			req.Host = tt.inputHost

			rr := httptest.NewRecorder()
			middleware.ServeHTTP(rr, req)

			if rr.Code != tt.expectedStatus {
				t.Errorf("handler returned wrong status code: got %v want %v",
					rr.Code, tt.expectedStatus)
			}

			switch tt.expectedStatus {
			case http.StatusTemporaryRedirect:
				location := rr.Header().Get("Location")
				if location != tt.expectedLocation {
					t.Errorf("handler returned wrong redirect location: got %v want %v",
						location, tt.expectedLocation)
				}
			case http.StatusOK:
				// Only check body for non-redirects
				if body := rr.Body.String(); body != tt.expectedBody {
					t.Errorf("handler returned unexpected body: got %v want %v",
						body, tt.expectedBody)
				}
			}
		})
	}
}

func TestWithTenantRouting(t *testing.T) {
	t.Parallel()

	staticMux := http.NewServeMux()
	staticMux.HandleFunc("GET /static", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	tenantMux := http.NewServeMux()
	tenantMux.HandleFunc("GET /tenant", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})

	t.Run("static route wins", func(t *testing.T) {
		var resolverCalled bool
		handler := WithTenantRouting(staticMux, func(*http.Request) (*http.ServeMux, error) {
			resolverCalled = true
			return tenantMux, nil
		})

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static", nil))

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
		}
		if resolverCalled {
			t.Fatal("tenant mux resolver should not be called for static routes")
		}
	})

	t.Run("unmatched route falls through to tenant mux", func(t *testing.T) {
		handler := WithTenantRouting(staticMux, func(*http.Request) (*http.ServeMux, error) {
			return tenantMux, nil
		})

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tenant", nil))

		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusAccepted)
		}
	})

	t.Run("nil resolver returns not found", func(t *testing.T) {
		handler := WithTenantRouting(staticMux, nil)

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/missing", nil))

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})

	t.Run("nil tenant mux returns not found", func(t *testing.T) {
		handler := WithTenantRouting(staticMux, func(*http.Request) (*http.ServeMux, error) {
			return nil, nil
		})

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tenant", nil))

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
	})

	t.Run("resolver error returns internal server error", func(t *testing.T) {
		handler := WithTenantRouting(staticMux, func(*http.Request) (*http.ServeMux, error) {
			return nil, errors.New("boom")
		})

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tenant", nil))

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
		}
	})
}

func TestWithPublicRouting(t *testing.T) {
	t.Parallel()

	publicMux := http.NewServeMux()
	publicMux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	var authCalls, tenantCalls int
	application := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	tenantMiddleware := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantCalls++
		application.ServeHTTP(w, r)
	})
	authMiddleware := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authCalls++
		if r.Header.Get("Authorization") != "Bearer valid" {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		tenantMiddleware.ServeHTTP(w, r)
	})
	handler := WithPublicRouting(publicMux, authMiddleware)

	resetCalls := func() {
		authCalls = 0
		tenantCalls = 0
	}

	t.Run("public route bypasses auth and tenant middleware", func(t *testing.T) {
		resetCalls()
		req := httptest.NewRequest(http.MethodGet, "/status?tenant=unknown", nil)
		req.Header.Set("X-Tenant-UUID", "invalid")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
		}
		if authCalls != 0 || tenantCalls != 0 {
			t.Fatalf("middleware calls = auth:%d tenant:%d, want both 0", authCalls, tenantCalls)
		}
	})

	t.Run("unregistered route requires authentication", func(t *testing.T) {
		resetCalls()
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/private", nil))

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
		}
		if authCalls != 1 || tenantCalls != 0 {
			t.Fatalf("middleware calls = auth:%d tenant:%d, want auth:1 tenant:0", authCalls, tenantCalls)
		}
	})

	t.Run("authenticated application route uses tenant middleware", func(t *testing.T) {
		resetCalls()
		req := httptest.NewRequest(http.MethodGet, "/private", nil)
		req.Header.Set("Authorization", "Bearer valid")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNoContent)
		}
		if authCalls != 1 || tenantCalls != 1 {
			t.Fatalf("middleware calls = auth:%d tenant:%d, want both 1", authCalls, tenantCalls)
		}
	})

	for _, test := range []struct {
		name   string
		method string
		path   string
	}{
		{name: "method mismatch", method: http.MethodPost, path: "/status"},
		{name: "subpath", method: http.MethodGet, path: "/status/admin"},
	} {
		t.Run(test.name+" remains protected", func(t *testing.T) {
			resetCalls()
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, httptest.NewRequest(test.method, test.path, nil))

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusUnauthorized)
			}
			if authCalls != 1 || tenantCalls != 0 {
				t.Fatalf("middleware calls = auth:%d tenant:%d, want auth:1 tenant:0", authCalls, tenantCalls)
			}
		})
	}
}
