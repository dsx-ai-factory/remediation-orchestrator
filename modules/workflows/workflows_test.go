// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflows

import (
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestRegisterWorkflowInMetadataValidationSession(t *testing.T) {
	rt := scriptrt.NewRuntimeWithModules(
		slogt.New(t),
		scriptrt.NewModules(scriptrt.WithBuiltin(NewModule(nil))),
	)
	session, err := rt.LoadScript(
		&scriptrt.Script{Name: "workflow.star", Contents: `
def repair():
    """Repair a system."""

register_workflow(repair)
`},
		scriptrt.WithMetadataValidationSession(),
	)
	if err != nil {
		t.Fatal(err)
	}

	entrypoints, err := session.GetEntrypoints()
	if err != nil {
		t.Fatal(err)
	}
	if len(entrypoints) != 1 || entrypoints[0].Type() != scriptrt.EntrypointTypeHTTP {
		t.Fatalf("entrypoints = %+v", entrypoints)
	}
}
