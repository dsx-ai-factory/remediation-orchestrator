// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package httpresponse_test

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse"
)

func ExampleHandler() {
	getRun := func(w http.ResponseWriter, r *http.Request) error {
		switch id := r.PathValue("id"); id {
		case "42":
			return httpresponse.WriteJSON(w, http.StatusOK, map[string]string{"id": id})
		case "broken":
			return &httpresponse.Error{
				Status:     http.StatusInternalServerError,
				Message:    "failed to load run",
				Cause:      errors.New("database connection refused"),
				LogMessage: "failed to load run",
			}
		default:
			return &httpresponse.Error{Status: http.StatusNotFound, Message: "run not found", Code: "run_not_found"}
		}
	}
	mux := http.NewServeMux()
	mux.Handle("GET /runs/{id}", httpresponse.Handler(slog.New(slog.DiscardHandler), getRun))

	for _, req := range []struct{ path, accept string }{
		{path: "/runs/42", accept: "application/json"},
		{path: "/runs/7", accept: "application/json"},
		{path: "/runs/7"},
		{path: "/runs/broken"},
	} {
		r := httptest.NewRequest(http.MethodGet, req.path, nil)
		if req.accept != "" {
			r.Header.Set("Accept", req.accept)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		fmt.Print(rec.Code, " ", rec.Body.String())
	}
	// Output:
	// 200 {"id":"42"}
	// 404 {"error":"run not found","code":"run_not_found"}
	// 404 run not found
	// 500 failed to load run
}
