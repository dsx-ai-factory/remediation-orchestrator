// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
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

	t.Run("unmatched browser route renders not found page", func(t *testing.T) {
		handler := WithTenantRouting(staticMux, func(*http.Request) (*http.ServeMux, error) {
			return tenantMux, nil
		})

		req := httptest.NewRequest(http.MethodGet, "/missing", nil)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
		}
		if body := rec.Body.String(); !strings.Contains(body, "Page not found.") || !strings.Contains(body, ">404<") {
			t.Fatalf("unexpected body: %q", body)
		}
	})

	for _, test := range []struct {
		name string
		path string
	}{
		{name: "static route", path: "/static"},
		{name: "tenant route", path: "/tenant"},
	} {
		t.Run(test.name+" preserves method not allowed", func(t *testing.T) {
			handler := WithTenantRouting(staticMux, func(*http.Request) (*http.ServeMux, error) {
				return tenantMux, nil
			})
			req := httptest.NewRequest(http.MethodPost, test.path, nil)
			req.Header.Set("Accept", "text/html")
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
			}
			if allow := rec.Header().Get("Allow"); !strings.Contains(allow, http.MethodGet) {
				t.Errorf("Allow = %q, want it to contain GET", allow)
			}
		})
	}

	t.Run("tenant method can match after static method mismatch", func(t *testing.T) {
		sharedStaticMux := http.NewServeMux()
		sharedStaticMux.HandleFunc("GET /shared", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		sharedTenantMux := http.NewServeMux()
		sharedTenantMux.HandleFunc("POST /shared", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusAccepted)
		})
		handler := WithTenantRouting(sharedStaticMux, func(*http.Request) (*http.ServeMux, error) {
			return sharedTenantMux, nil
		})
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/shared", nil))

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

		for _, accept := range []string{"text/html", "text/plain"} {
			req := httptest.NewRequest(http.MethodGet, "/tenant", nil)
			req.Header.Set("Accept", accept)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusInternalServerError {
				t.Errorf("Accept %s: status = %d, want 500", accept, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "tenant route unavailable") {
				t.Errorf("Accept %s: missing original routing error message", accept)
			}
			if strings.Contains(rec.Body.String(), "boom") {
				t.Errorf("Accept %s: exposed previously private resolver error", accept)
			}
		}
	})
}

func TestWithPageRecoveryHandlerRendersStatusPageForBrowser(t *testing.T) {
	logger := slogt.New(t)
	handler := WithPageRecoveryHandler(logger, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	req := httptest.NewRequest(http.MethodGet, "/workflows", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	if body := rec.Body.String(); !strings.Contains(body, "Something went wrong.") || !strings.Contains(body, ">500<") {
		t.Fatalf("unexpected body: %q", body)
	}
}

func TestWithRecoveryHandlerDoesNotAppendStatusPageAfterResponseStarts(t *testing.T) {
	logger := slogt.New(t)
	panickingHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "partial response")
		panic("boom")
	})
	// Match production, where a context-aware recovery layer runs inside a
	// transport-level recovery layer.
	handler := WithRecoveryHandler(logger, WithPageRecoveryHandler(logger, panickingHandler))
	req := httptest.NewRequest(http.MethodGet, "/workflows", nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		handler.ServeHTTP(rec, req)
	}()

	if recovered != "boom" {
		t.Fatalf("recovered = %v, want the original panic", recovered)
	}
	if rec.Code != http.StatusAccepted {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusAccepted)
	}
	if body := rec.Body.String(); body != "partial response" {
		t.Errorf("body = %q, want only the partial response", body)
	}
}

func TestWithRecoveryHandlerAllowsFinalErrorAfterInformationalHeaders(t *testing.T) {
	for _, status := range []int{http.StatusContinue, http.StatusEarlyHints} {
		for _, renderPage := range []bool{false, true} {
			t.Run(fmt.Sprintf("status=%d/page=%t", status, renderPage), func(t *testing.T) {
				logger := slogt.New(t)
				leaf := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(status)
					panic("after informational headers")
				})
				var handler http.Handler = leaf
				if renderPage {
					handler = WithPageRecoveryHandler(logger, handler)
				}
				// ResponseRecorder treats the first status as final, so a real
				// connection is needed to verify informational headers followed by 500.
				server := httptest.NewServer(WithRecoveryHandler(logger, handler))
				t.Cleanup(server.Close)
				var informational []int
				trace := &httptrace.ClientTrace{Got1xxResponse: func(code int, _ textproto.MIMEHeader) error {
					informational = append(informational, code)
					return nil
				}}
				req, err := http.NewRequestWithContext(httptrace.WithClientTrace(t.Context(), trace), http.MethodGet, server.URL, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Accept", "text/html")
				res, err := server.Client().Do(req)
				if err != nil {
					t.Fatalf("final response after %d: %v", status, err)
				}
				defer res.Body.Close()
				body, err := io.ReadAll(res.Body)
				if err != nil {
					t.Fatal(err)
				}
				if len(informational) != 1 || informational[0] != status {
					t.Errorf("informational responses = %v, want [%d]", informational, status)
				}
				if res.StatusCode != http.StatusInternalServerError {
					t.Errorf("final status = %d, want 500", res.StatusCode)
				}
				if renderPage {
					if !strings.Contains(string(body), "Something went wrong.") {
						t.Errorf("missing styled error: %q", body)
					}
				} else if string(body) != "Internal Server Error\n" {
					t.Errorf("body = %q, want plain error", body)
				}
			})
		}
	}
}

func TestWithRecoveryHandlerDoesNotWriteAfterProtocolSwitch(t *testing.T) {
	logger := slogt.New(t)
	handler := WithRecoveryHandler(logger, WithPageRecoveryHandler(logger, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusSwitchingProtocols)
		panic("after protocol switch")
	})))
	rec := httptest.NewRecorder()
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	if recovered != "after protocol switch" {
		t.Errorf("panic = %v, want original panic", recovered)
	}
	if rec.Code != http.StatusSwitchingProtocols {
		t.Errorf("status = %d, want 101", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Errorf("wrote error body after protocol switch: %q", rec.Body.String())
	}
}

func TestWithRecoveryHandlerPreservesOptionalResponseWriterInterfaces(t *testing.T) {
	logger := slogt.New(t)
	var hasFlusher bool
	handler := WithRecoveryHandler(logger, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, hasFlusher = w.(http.Flusher)
		w.WriteHeader(http.StatusNoContent)
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	if !hasFlusher {
		t.Fatal("wrapped response writer no longer implements http.Flusher")
	}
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

func TestWithRecoveryHandlerReplacesStaleContentLength(t *testing.T) {
	logger := slogt.New(t)
	leaf := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "5")
		panic("before body")
	})
	// ResponseRecorder does not enforce Content-Length; a real server exposes
	// rejected writes and truncated response bodies to the client.
	server := httptest.NewServer(WithRecoveryHandler(logger, WithPageRecoveryHandler(logger, leaf)))
	t.Cleanup(server.Close)
	req, err := http.NewRequest(http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/html")
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read replacement response: %v", err)
	}
	if res.StatusCode != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", res.StatusCode)
	}
	if !strings.Contains(string(body), "Something went wrong.") {
		t.Errorf("missing error page in response: %q", body)
	}
}

func TestWithTenantRoutingPreservesGeneratedRedirects(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, path := range []string{"/missing//path?tenant=example", "//known", "/parent/../missing"} {
			for _, resolution := range []struct {
				name    string
				enabled bool
			}{
				{name: "static only"}, {name: "with tenant mux", enabled: true},
			} {
				t.Run(method+" "+path+" "+resolution.name, func(t *testing.T) {
					staticMux, tenantMux := http.NewServeMux(), http.NewServeMux()
					tenantMux.HandleFunc("GET /known", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
					var resolver TenantMuxResolver
					if resolution.enabled {
						resolver = func(*http.Request) (*http.ServeMux, error) { return tenantMux, nil }
					}
					req := httptest.NewRequest(method, path, nil)
					req.Header.Set("Accept", "text/html")
					want, got := httptest.NewRecorder(), httptest.NewRecorder()
					tenantMux.ServeHTTP(want, req)
					WithTenantRouting(staticMux, resolver).ServeHTTP(got, req)
					if got.Code != want.Code {
						t.Errorf("status = %d, want %d", got.Code, want.Code)
					}
					if got.Header().Get("Location") != want.Header().Get("Location") {
						t.Errorf("Location = %q, want %q", got.Header().Get("Location"), want.Header().Get("Location"))
					}
					if got.Body.String() != want.Body.String() {
						t.Errorf("redirect body changed: %q", got.Body.String())
					}
				})
			}
		}
	}
}

func TestStatusPageMiddlewarePreservesHandledErrors(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			logger := slogt.New(t)
			mux := http.NewServeMux()
			mux.HandleFunc("GET /page", func(w http.ResponseWriter, _ *http.Request) {
				logger.Error("optional panel unavailable")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, "inline error with usable page")
			})
			req := httptest.NewRequest(http.MethodGet, "/page", nil)
			req.Header.Set("Accept", "text/html")
			rec := httptest.NewRecorder()
			WithRecoveryHandler(logger, WithTenantRouting(mux, nil)).ServeHTTP(rec, req)
			if rec.Code != status {
				t.Errorf("status = %d, want %d", rec.Code, status)
			}
			if rec.Body.String() != "inline error with usable page" {
				t.Errorf("handled response was replaced: %q", rec.Body.String())
			}
		})
	}
}

func TestWithRecoveryHandlerKeepsBackgroundErrorsPlain(t *testing.T) {
	for _, test := range []struct{ name, header, value string }{
		{name: "htmx", header: "HX-Request", value: "true"},
		{name: "fetch", header: "Sec-Fetch-Dest", value: "empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := WithPageRecoveryHandler(slogt.New(t), http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
			req := httptest.NewRequest(http.MethodGet, "/page", nil)
			req.Header.Set("Accept", "text/html")
			req.Header.Set(test.header, test.value)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", rec.Code)
			}
			if rec.Body.String() != "Internal Server Error\n" {
				t.Errorf("background error became a page: %q", rec.Body.String())
			}
			for _, header := range []string{"Location", "HX-Redirect", "HX-Refresh"} {
				if got := rec.Header().Get(header); got != "" {
					t.Errorf("unexpected %s = %q", header, got)
				}
			}
		})
	}
}
