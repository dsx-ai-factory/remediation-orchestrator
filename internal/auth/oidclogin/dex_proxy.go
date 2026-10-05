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
	"net/http"
	"net/http/httputil"
	"net/url"
)

// NewDexProxy returns an HTTP handler that reverse-proxies requests to the Dex
// backend. Error responses from Dex are intercepted so users never see Dex's
// UI.
func NewDexProxy(backendURL *url.URL, loginPath string) http.Handler {
	proxy := httputil.NewSingleHostReverseProxy(backendURL)

	// Intercept query-string errors (e.g. IdP callback errors) before proxying.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("error") != "" {
			msg := r.URL.Query().Get("error_description")
			if msg == "" {
				msg = r.URL.Query().Get("error")
			}
			http.Redirect(w, r, loginPath+"?error="+url.QueryEscape(msg), http.StatusFound)
			return
		}

		// Capture the response so Dex error pages never reach the browser.
		rec := &responseInterceptor{header: make(http.Header), code: http.StatusOK}
		proxy.ServeHTTP(rec, r)

		if rec.code >= 400 {
			http.Redirect(w, r, loginPath+"?error="+url.QueryEscape("Authentication service error"), http.StatusFound)
			return
		}

		// Flush the successful response to the real writer.
		for k, v := range rec.header {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.code)
		w.Write(rec.body)
	})
}

// responseInterceptor buffers an HTTP response so we can inspect the status
// before sending it to the client.
type responseInterceptor struct {
	header http.Header
	body   []byte
	code   int
}

func (r *responseInterceptor) Header() http.Header { return r.header }

func (r *responseInterceptor) Write(b []byte) (int, error) {
	r.body = append(r.body, b...)
	return len(b), nil
}

func (r *responseInterceptor) WriteHeader(code int) { r.code = code }
