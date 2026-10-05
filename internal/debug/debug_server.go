// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package debug

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
)

// DebugServer is responsible for serving health and debug endpoints.
type DebugServer struct {
	logger *slog.Logger
}

// NewDebugServer creates a new DebugServer instance.
func NewDebugServer(logger *slog.Logger) *DebugServer {
	return &DebugServer{logger: logger}
}

// RegisterRoutes registers the service endpoints in the provided ServeMux.
func (s *DebugServer) RegisterRoutes(mux router.ServeMux) {
	mux.HandleFunc("/healthz", s.Healthz)
	mux.HandleFunc("/readyz", s.Readyz)
}

// Healthz is a simple endpoint that returns 200 OK to indicate that the service is healthy.
func (s *DebugServer) Healthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "OK")
}

// Readyz is a simple endpoint that returns 200 OK to indicate that the service is ready.
func (s *DebugServer) Readyz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "OK")
}
