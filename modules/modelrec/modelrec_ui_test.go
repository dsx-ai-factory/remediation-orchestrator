// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package modelrec

import (
	"net/http"
	"slices"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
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
		"GET /system/modelrec",
		"GET /system/modelrec/{id}",
	}
	if !slices.Equal(mux.patterns, want) {
		t.Fatalf("registered routes = %v, want %v", mux.patterns, want)
	}
}
