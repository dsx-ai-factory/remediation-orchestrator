// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"bytes"
	"log/slog"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

func serveNotFound(w http.ResponseWriter, r *http.Request) {
	rendered, err := htmlutil.WriteStatusPage(w, r, http.StatusNotFound)
	if err != nil {
		slog.Error("failed to render status page", "status", http.StatusNotFound, "error", err)
	}
	if !rendered {
		http.NotFound(w, r)
	}
}

type bufferedMuxResponse struct {
	header     http.Header
	body       bytes.Buffer
	statusCode int
}

func newBufferedMuxResponse() *bufferedMuxResponse {
	return &bufferedMuxResponse{header: make(http.Header)}
}

func (r *bufferedMuxResponse) Header() http.Header { return r.header }

func (r *bufferedMuxResponse) WriteHeader(statusCode int) {
	if r.statusCode == 0 {
		r.statusCode = statusCode
	}
}

func (r *bufferedMuxResponse) Write(body []byte) (int, error) {
	if r.statusCode == 0 {
		r.statusCode = http.StatusOK
	}
	return r.body.Write(body)
}

func (r *bufferedMuxResponse) replay(w http.ResponseWriter) {
	for name, values := range r.header {
		w.Header()[name] = append([]string(nil), values...)
	}
	statusCode := r.statusCode
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	w.WriteHeader(statusCode)
	_, _ = w.Write(r.body.Bytes())
}

// An empty mux pattern also covers redirects and method mismatches. Capture the
// generated response so only a real 404 is replaced with a status page.
func generatedMuxResponse(r *http.Request, handler http.Handler) *bufferedMuxResponse {
	response := newBufferedMuxResponse()
	handler.ServeHTTP(response, r)
	if response.statusCode == http.StatusNotFound {
		return nil
	}
	return response
}
