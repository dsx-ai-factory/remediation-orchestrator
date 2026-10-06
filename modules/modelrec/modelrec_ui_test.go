// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package modelrec

import (
	"net/http"
	"slices"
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

func TestModule_RegisterRoutes(t *testing.T) {
	mux := &recordingMux{}

	(&Module{}).RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))

	want := []string{
		"GET /debug/modelrec",
		"GET /debug/modelrec/{id}",
	}
	if !slices.Equal(mux.patterns, want) {
		t.Fatalf("registered routes = %v, want %v", mux.patterns, want)
	}
}
