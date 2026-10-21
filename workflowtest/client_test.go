// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowtest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStartWorkflowRefusesRedirects(t *testing.T) {
	statuses := []int{
		http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect,
	}

	for _, status := range statuses {
		t.Run(fmt.Sprintf("HTTP_%d", status), func(t *testing.T) {
			var originRequests atomic.Int32
			var destinationRequests atomic.Int32
			destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				destinationRequests.Add(1)
			}))
			t.Cleanup(destination.Close)

			body := fmt.Sprintf("redirect status %d", status)
			origin := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				originRequests.Add(1)
				writer.Header().Set("Location", destination.URL)
				writer.WriteHeader(status)
				fmt.Fprint(writer, body)
			}))
			t.Cleanup(origin.Close)

			environment := &Environment{
				BaseURL:    origin.URL,
				httpClient: newHTTPClient(),
			}
			_, err := environment.StartWorkflow(context.Background(), "test.star", "test", map[string]any{"value": true})
			if err == nil {
				t.Fatal("StartWorkflow() error = nil, want redirect response error")
			}
			for _, detail := range []string{fmt.Sprintf("HTTP %d", status), body} {
				if !strings.Contains(err.Error(), detail) {
					t.Fatalf("StartWorkflow() error = %q, want detail %q", err, detail)
				}
			}
			if got := originRequests.Load(); got != 1 {
				t.Fatalf("origin requests = %d, want 1", got)
			}
			if got := destinationRequests.Load(); got != 0 {
				t.Fatalf("destination requests = %d, want 0", got)
			}
		})
	}
}
