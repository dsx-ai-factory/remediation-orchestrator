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

import "sync"

// CommandOutcome records how a resolved command was served, so a run can be
// audited for which commands the simulator answered faithfully vs guessed.
type CommandOutcome string

const (
	// OutcomeSilentSuccess: the command's mode short-circuited to an empty
	// success (silent_success), no renderer involved.
	OutcomeSilentSuccess CommandOutcome = "silent_success"
	// OutcomeSample: served from a captured/harvested sample -- real output.
	OutcomeSample CommandOutcome = "sample"
	// OutcomeRenderer: served by a state-driven ActionKind renderer.
	OutcomeRenderer CommandOutcome = "renderer"
	// OutcomeFallback: served by a fallback renderer (passthrough/veracity) --
	// a generic synthetic answer, not state-driven. These are the prime
	// candidates for harvesting real samples.
	OutcomeFallback CommandOutcome = "fallback"
	// OutcomeUnmatched: nothing handled it; the unmatched-command policy applied.
	OutcomeUnmatched CommandOutcome = "unmatched"
)

// CommandCoverageEntry is one resolved command and how it was served.
type CommandCoverageEntry struct {
	NodeID  string
	Command string
	Mode    CommandMode
	Outcome CommandOutcome
}

// commandCoverage accumulates per-command outcomes. It is only allocated when
// coverage tracking is enabled, so a long-running simulation that never opts in
// pays nothing and does not grow unboundedly.
type commandCoverage struct {
	mu      sync.Mutex
	entries []CommandCoverageEntry
}

// EnableCommandCoverage turns on command-coverage recording. Subsequent
// ResolveCommand/ResolveEvent calls are recorded until ResetCommandCoverage or
// a new EnableCommandCoverage. Calling it again clears prior entries.
func (c *ClusterState) EnableCommandCoverage() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.coverage = &commandCoverage{}
}

func (c *ClusterState) recordCoverage(entry CommandCoverageEntry) {
	c.mu.RLock()
	cov := c.coverage
	c.mu.RUnlock()
	if cov == nil {
		return
	}
	cov.mu.Lock()
	cov.entries = append(cov.entries, entry)
	cov.mu.Unlock()
}

// CommandCoverage returns a copy of the recorded entries in resolution order.
// Empty if coverage was never enabled.
func (c *ClusterState) CommandCoverage() []CommandCoverageEntry {
	c.mu.RLock()
	cov := c.coverage
	c.mu.RUnlock()
	if cov == nil {
		return nil
	}
	cov.mu.Lock()
	defer cov.mu.Unlock()
	out := make([]CommandCoverageEntry, len(cov.entries))
	copy(out, cov.entries)
	return out
}

// CommandCoverageSummary returns counts per outcome across recorded commands.
// fallback + unmatched are the "synthetic / not yet harvested" gap.
func (c *ClusterState) CommandCoverageSummary() map[CommandOutcome]int {
	summary := make(map[CommandOutcome]int)
	for _, e := range c.CommandCoverage() {
		summary[e.Outcome]++
	}
	return summary
}
