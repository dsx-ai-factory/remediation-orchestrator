// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	. "github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

// TestCommandCoverageRecording verifies coverage is off by default, and once
// enabled records each resolved command's outcome -- distinguishing real output
// (sample) from synthetic fallback (passthrough) and unmatched commands, which
// is the signal for which commands to harvest.
func TestCommandCoverageRecording(t *testing.T) {
	cluster := newRenderedCluster("node-a", "node-b")

	// Off by default: nothing recorded, no allocation.
	if _, err := cluster.ResolveCommand("node-b", "squeue"); err != nil {
		t.Fatalf("resolve before enable: %v", err)
	}
	if cov := cluster.CommandCoverage(); cov != nil {
		t.Fatalf("expected no coverage before enable, got %d entries", len(cov))
	}

	cluster.EnableCommandCoverage()

	// node-a: a sample-backed command (real captured output).
	dir := t.TempDir()
	blob, _ := json.Marshal(map[string]any{"stdout": "sample out\n", "exit_code": 0})
	if err := os.WriteFile(filepath.Join(dir, "s.json"), blob, 0o644); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	scenario := &Scenario{
		ID:           "cov",
		InitialState: "x",
		BaseDir:      dir,
		Commands:     map[string]CommandMode{"my-sample-probe": CommandModeSample},
		Samples:      []Sample{{Command: "my-sample-probe", Path: "s.json"}},
	}
	if err := cluster.InjectScenario("node-a", scenario); err != nil {
		t.Fatalf("inject scenario: %v", err)
	}

	resolve := func(node, cmd string) {
		if _, err := cluster.ResolveCommand(node, cmd); err != nil {
			t.Fatalf("resolve %q on %s: %v", cmd, node, err)
		}
	}
	resolve("node-a", "my-sample-probe")            // expect sample
	resolve("node-b", "squeue")                     // expect fallback (passthrough)
	resolve("node-b", "zzqq-nonexistent-command-9") // expect unmatched

	got := cluster.CommandCoverage()
	if len(got) != 3 {
		t.Fatalf("expected 3 recorded entries (post-enable), got %d: %+v", len(got), got)
	}

	byCmd := map[string]CommandOutcome{}
	for _, e := range got {
		byCmd[e.Command] = e.Outcome
	}
	if byCmd["my-sample-probe"] != OutcomeSample {
		t.Errorf("sample command outcome = %q, want sample", byCmd["my-sample-probe"])
	}
	if byCmd["squeue"] != OutcomeFallback {
		t.Errorf("squeue outcome = %q, want fallback", byCmd["squeue"])
	}
	if byCmd["zzqq-nonexistent-command-9"] != OutcomeUnmatched {
		t.Errorf("nonexistent command outcome = %q, want unmatched", byCmd["zzqq-nonexistent-command-9"])
	}

	summary := cluster.CommandCoverageSummary()
	if summary[OutcomeSample] != 1 || summary[OutcomeFallback] != 1 || summary[OutcomeUnmatched] != 1 {
		t.Errorf("summary = %v, want one each of sample/fallback/unmatched", summary)
	}
}
