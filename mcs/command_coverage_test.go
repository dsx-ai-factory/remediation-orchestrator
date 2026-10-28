// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func TestCommandCoverageDistinguishesCustomOverrideFromDefaultRenderer(t *testing.T) {
	cluster := mcs.NewClusterState("node-1")
	cluster.RegisterRenderer(mcs.ActionObservation, func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		return mcs.CommandResponse{Stdout: "builtin"}, true, nil
	})
	cluster.EnableCommandCoverage()
	event := mcs.ClassifySSHCommand("node-1", "probe")
	for _, renderer := range []mcs.RendererFunc{
		nil,
		func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
			return mcs.CommandResponse{Stdout: "custom"}, true, nil
		},
		func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
			return mcs.CommandResponse{}, false, nil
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
	for i, want := range []mcs.CommandOutcome{mcs.OutcomeRenderer, mcs.OutcomeOverride, mcs.OutcomeRenderer} {
		if entries[i].Outcome != want {
			t.Errorf("coverage[%d].Outcome = %q, want %q", i, entries[i].Outcome, want)
		}
	}
	counts := cluster.CommandCoverageSummary()
	if counts[mcs.OutcomeRenderer] != 2 || counts[mcs.OutcomeOverride] != 1 {
		t.Fatalf("coverage counts = %v", counts)
	}
}

func TestFormatCoverageReportAccountsForOverridesSeparately(t *testing.T) {
	report := mcs.FormatCoverageReport([]mcs.CommandCoverageEntry{
		{Command: "sample", Outcome: mcs.OutcomeSample},
		{Command: "state-renderer", Outcome: mcs.OutcomeRenderer},
		{Command: "custom", Outcome: mcs.OutcomeOverride},
		{Command: "fallback", Outcome: mcs.OutcomeFallback},
		{Command: "unmatched", Outcome: mcs.OutcomeUnmatched},
		{Command: "silent", Outcome: mcs.OutcomeSilentSuccess},
	})
	for _, want := range []string{
		"MCS command coverage: 6 command(s)",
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
