// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package featureflags

import (
	"net/http"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
)

type recordingMux struct {
	patterns []string
}

func (m *recordingMux) Handle(pattern string, _ http.Handler) {
	m.patterns = append(m.patterns, pattern)
}

func (m *recordingMux) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
}

func TestModule_RegisterAuthorizedRoutes(t *testing.T) {
	module := &Module{}
	rec := &recordingMux{}
	authMux := authz.NewAuthorizedMux(rec, authz.NewAllowAllAuthorizer())
	module.RegisterAuthorizedRoutes(authMux)

	want := []string{
		"GET /debug/feature-flags",
		"POST /api/v1/feature-flags",
		"PUT /api/v1/feature-flags/{flag_name}",
		"DELETE /api/v1/feature-flags/{flag_name}",
		"GET /api/v1/feature-flags/ambient-state/{workflow_id}",
	}
	if len(rec.patterns) != len(want) {
		t.Fatalf("registered %d routes, want %d: %v", len(rec.patterns), len(want), rec.patterns)
	}
	for i := range want {
		if rec.patterns[i] != want[i] {
			t.Errorf("route %d = %q, want %q", i, rec.patterns[i], want[i])
		}
	}
}
