// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcs

import (
	"fmt"
	"sort"
	"strings"
)

// FormatCoverageReport renders recorded command-coverage entries into a human
// readable report: per-outcome counts, the faithful-vs-gap split, and the
// distinct commands the simulator answered synthetically (fallback) or couldn't
// handle (unmatched) -- the list of commands worth harvesting real samples for.
func FormatCoverageReport(entries []CommandCoverageEntry) string {
	var b strings.Builder
	total := len(entries)
	fmt.Fprintf(&b, "MCS command coverage: %d command(s)\n", total)
	if total == 0 {
		return b.String()
	}

	counts := make(map[CommandOutcome]int, 5)
	for _, e := range entries {
		counts[e.Outcome]++
	}

	rows := []struct {
		outcome CommandOutcome
		label   string
	}{
		{OutcomeSample, "real captured output"},
		{OutcomeRenderer, "state-driven renderer"},
		{OutcomeFallback, "synthetic passthrough  (harvest candidate)"},
		{OutcomeUnmatched, "no handler             (harvest candidate)"},
		{OutcomeSilentSuccess, "silent success"},
	}
	for _, r := range rows {
		fmt.Fprintf(&b, "  %-14s %3d  (%3d%%)  %s\n", r.outcome, counts[r.outcome], percent(counts[r.outcome], total), r.label)
	}

	faithful := counts[OutcomeSample] + counts[OutcomeRenderer]
	gap := counts[OutcomeFallback] + counts[OutcomeUnmatched]
	fmt.Fprintf(&b, "\nfaithful (sample+renderer): %d%%\n", percent(faithful, total))
	fmt.Fprintf(&b, "gap (fallback+unmatched):   %d%%\n", percent(gap, total))

	// Distinct commands the sim guessed or couldn't handle -- the harvest list.
	firstSeen := make(map[string]CommandOutcome)
	var gapCmds []string
	for _, e := range entries {
		if e.Outcome != OutcomeFallback && e.Outcome != OutcomeUnmatched {
			continue
		}
		if _, ok := firstSeen[e.Command]; !ok {
			firstSeen[e.Command] = e.Outcome
			gapCmds = append(gapCmds, e.Command)
		}
	}
	if len(gapCmds) > 0 {
		sort.Strings(gapCmds)
		fmt.Fprintf(&b, "\nHarvest candidates (%d distinct command(s) the sim guessed):\n", len(gapCmds))
		for _, cmd := range gapCmds {
			fmt.Fprintf(&b, "  [%-9s] %s\n", firstSeen[cmd], commandLabel(cmd))
		}
	}
	return b.String()
}

func percent(n, total int) int {
	if total == 0 {
		return 0
	}
	return n * 100 / total
}

// commandLabel renders a command for the report: first non-empty line, capped,
// so a multi-line script shows as one readable line.
func commandLabel(command string) string {
	for _, line := range strings.Split(command, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(line) > 70 {
			return line[:67] + "..."
		}
		return line
	}
	return "(empty)"
}
