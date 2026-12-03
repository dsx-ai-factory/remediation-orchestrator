// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package rocs_test

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/rocs"
)

func TestCommandCoverageDistinguishesCustomOverrideFromDefaultRenderer(t *testing.T) {
	cluster := rocs.NewClusterState("node-1")
	cluster.RegisterRenderer(rocs.ActionObservation, func(rocs.RenderContext) (rocs.CommandResponse, bool, error) {
		return rocs.CommandResponse{Stdout: "builtin"}, true, nil
	})
	cluster.EnableCommandCoverage()
	event := rocs.ClassifySSHCommand("node-1", "probe")
	for _, renderer := range []rocs.RendererFunc{
		nil,
		func(rocs.RenderContext) (rocs.CommandResponse, bool, error) {
			return rocs.CommandResponse{Stdout: "custom"}, true, nil
		},
		func(rocs.RenderContext) (rocs.CommandResponse, bool, error) {
			return rocs.CommandResponse{}, false, nil
		},
	} {
		if _, resolveErr := cluster.ResolveEventWithRenderer(event, renderer); resolveErr != nil {
			t.Fatal(resolveErr)
		}
	}
	entries := cluster.CommandCoverage()
	if len(entries) != 3 {
		t.Fatalf("coverage entries = %+v, want three entries", entries)
	}
	for i, want := range []rocs.CommandOutcome{rocs.OutcomeRenderer, rocs.OutcomeOverride, rocs.OutcomeRenderer} {
		if entries[i].Outcome != want {
			t.Errorf("coverage[%d].Outcome = %q, want %q", i, entries[i].Outcome, want)
		}
	}
	counts := cluster.CommandCoverageSummary()
	if counts[rocs.OutcomeRenderer] != 2 || counts[rocs.OutcomeOverride] != 1 {
		t.Fatalf("coverage counts = %v", counts)
	}
}

func TestFormatCoverageReportAccountsForOverridesSeparately(t *testing.T) {
	report := rocs.FormatCoverageReport([]rocs.CommandCoverageEntry{
		{Command: "sample", Outcome: rocs.OutcomeSample},
		{Command: "state-renderer", Outcome: rocs.OutcomeRenderer},
		{Command: "custom", Outcome: rocs.OutcomeOverride},
		{Command: "fallback", Outcome: rocs.OutcomeFallback},
		{Command: "unmatched", Outcome: rocs.OutcomeUnmatched},
		{Command: "silent", Outcome: rocs.OutcomeSilentSuccess},
	})
	for _, want := range []string{
		"ROCS command coverage: 6 command(s)",
		"faithful (sample+renderer): 33%",
		"gap (fallback+unmatched):   33%",
		"override (custom renderer): 16%",
		"custom renderer override (not classified as faithful)",
		"Harvest candidates (2 distinct command(s)",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report missing %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "] custom") {
		t.Fatalf("override must not be included in the harvest list:\n%s", report)
	}
}
