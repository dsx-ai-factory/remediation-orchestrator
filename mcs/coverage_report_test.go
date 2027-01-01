// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"strings"
	"testing"

	. "github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func TestFormatCoverageReport(t *testing.T) {
	entries := []CommandCoverageEntry{
		{NodeID: "n1", Command: "nvidia-smi -q", Outcome: OutcomeSample},
		{NodeID: "n1", Command: "nvidia-smi -r", Outcome: OutcomeRenderer},
		{NodeID: "n1", Command: "scontrol ping", Outcome: OutcomeFallback},
		{NodeID: "n1", Command: "scontrol ping", Outcome: OutcomeFallback}, // dup -> one gap entry
		{NodeID: "n1", Command: "zzz-unknown", Outcome: OutcomeUnmatched},
	}

	report := FormatCoverageReport(entries)

	for _, want := range []string{
		"MCS command coverage: 5 command(s)",
		"faithful (sample+renderer): 40%", // 2/5
		"gap (fallback+unmatched):   60%", // 3/5
		"Harvest candidates (2 distinct command(s)",
		"scontrol ping",
		"zzz-unknown",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report missing %q:\n%s", want, report)
		}
	}

	// A non-gap command must not appear in the harvest-candidate list.
	if strings.Count(report, "nvidia-smi -q") != 0 {
		t.Errorf("sample command should not be a harvest candidate:\n%s", report)
	}
}

func TestFormatCoverageReportEmpty(t *testing.T) {
	if got := FormatCoverageReport(nil); !strings.Contains(got, "0 command(s)") {
		t.Errorf("empty report = %q", got)
	}
}
