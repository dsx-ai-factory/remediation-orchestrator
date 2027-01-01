// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporal

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// The two settings are both strings, so a swap compiles and would put the
// Remediation Orchestrator host into every workflow and schedule link.
func TestRegisteredConstructorReadsTheUIAndHostSettings(t *testing.T) {
	t.Parallel()
	r, ok := modules.LookupConstruct("temporal")
	if !ok {
		t.Fatal("temporal did not register a constructor")
	}
	infra := modules.NoopInfra()
	infra.Config = modules.Config{
		TemporalUIBaseURL: "https://temporal.example.com/namespaces/default/",
		MaestroHostname:   "orchestrator.example.com",
	}
	mod, err := r.Construct(r.NewConfig(), modules.NewLoader(), infra, worker.NewMockWorker())
	if err != nil {
		t.Fatalf("Construct: %v", err)
	}
	m := mod.(*Module)
	if m.temporalUIBaseURL != infra.Config.TemporalUIBaseURL {
		t.Errorf("temporalUIBaseURL = %q, want %q", m.temporalUIBaseURL, infra.Config.TemporalUIBaseURL)
	}
	if want := "https://orchestrator.example.com"; m.hostname != want {
		t.Errorf("hostname = %q, want %q", m.hostname, want)
	}
}
