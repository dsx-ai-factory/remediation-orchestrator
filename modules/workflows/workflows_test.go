// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflows

import (
	"strings"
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

func TestRegisterWorkflowDocstringValidation(t *testing.T) {
	cases := []struct{ name, source, wantErr string }{
		{"missing sections", `def check(node_id):
    """Check a node."""
    return {"node_id": node_id}
register_workflow(check)`, "parameter \"node_id\""},
		{"no docstring", `def check(node_id):
    return node_id
register_workflow(check)`, "parameter \"node_id\""},
		{"partial arguments", `def check(node_id, other):
    """Check.

    Args:
        node_id: string, node identifier.
    """
register_workflow(check)`, "parameter \"other\""},
		{"missing return", `def check(node_id):
    """Check.

    Args:
        node_id: string, node identifier.
    """
    return {"node_id": node_id}
register_workflow(check)`, "requires a Returns"},
		{"return without inputs", `def check():
    """Check."""
    if True:
        return {"ok": True}
register_workflow(check)`, "requires a Returns"},
		{"valid", `def check(node_id):
    """Check.

    Args:
        node_id: string, node identifier.

    Returns:
        dict: result.
    """
    return {"node_id": node_id}
register_workflow(check)`, ""},
		{"none return", `def check():
    return None
register_workflow(check)`, ""},
		{"bare return", `def check():
    return
register_workflow(check)`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, metadata := range []bool{false, true} {
				rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithBuiltin(NewModule(nil))))
				option := scriptrt.WithValidationSession()
				if metadata {
					option = scriptrt.WithMetadataValidationSession()
				}
				_, err := rt.LoadScript(&scriptrt.Script{Name: "check.star", Contents: tc.source}, option)
				if tc.wantErr == "" {
					if err != nil {
						t.Fatalf("metadata=%v: %v", metadata, err)
					}
				} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("metadata=%v: got %v, want %q", metadata, err, tc.wantErr)
				}
			}
		})
	}
}

func TestPreviouslyAcceptedWorkflowRemainsLoadable(t *testing.T) {
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithBuiltin(NewModule(nil))))
	script := &scriptrt.Script{Name: "previous.star", Contents: `
def check(node_id):
    return {"node_id": node_id}
register_workflow(check)
`}
	session, err := rt.LoadScript(script)
	if err != nil {
		t.Fatalf("load previously accepted script for execution or replay: %v", err)
	}
	if _, err := session.GetWorkflow("check"); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.LoadScript(script, scriptrt.WithMetadataValidationSession()); err == nil {
		t.Fatal("new uploads must reject undocumented workflow parameters")
	}
}
