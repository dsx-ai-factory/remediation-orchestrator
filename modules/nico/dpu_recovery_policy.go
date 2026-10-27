// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// DpuRecoveryPolicy requires site-reviewed state and health signals because
// lifecycle and health-source defaults cannot establish recovery across sites.
type DpuRecoveryPolicy struct {
	ContractReference string
	HostReadyStates   []string
	DpuReadyStates    []string
	DpuDownStates     []string
	TerminalStates    []string
	HealthSource      string
	RequiredProbes    []string
	Timeout           time.Duration
	PollInterval      time.Duration
	StableFor         time.Duration
	MaxHealthAge      time.Duration
	MaxReadFailures   int
}

// Attrs exposes the contract reference to Starlark so workflows can identify
// the site-reviewed recovery policy. The reference does not grant approval or
// enable remediation; the monitor uses the typed policy's state, health, and
// timing requirements to verify recovery.
func (p *DpuRecoveryPolicy) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"contract_reference": scriptrt.MakeStarValue("Reviewed recovery contract", p.ContractReference),
	}
}

func (p *DpuRecoveryPolicy) validate(action string) error {
	if p == nil || strings.TrimSpace(p.ContractReference) == "" || strings.TrimSpace(p.HealthSource) == "" {
		return fmt.Errorf("a recovery policy with contract_reference and health_source is required")
	}
	if action != "restart" && action != "firmware" {
		return fmt.Errorf("action must be restart or firmware")
	}
	for _, group := range [][]string{p.HostReadyStates, p.DpuReadyStates, p.RequiredProbes} {
		if len(group) == 0 {
			return fmt.Errorf("host/DPU ready states and required probes must be explicit")
		}
	}
	for _, group := range [][]string{p.HostReadyStates, p.DpuReadyStates, p.DpuDownStates, p.TerminalStates, p.RequiredProbes} {
		seen := make(map[string]bool)
		for _, value := range group {
			if strings.TrimSpace(value) == "" || value != strings.TrimSpace(value) || seen[value] {
				return fmt.Errorf("policy names must be nonempty, trimmed, and unique")
			}
			seen[value] = true
		}
	}
	if action == "restart" && len(p.DpuDownStates) == 0 {
		return fmt.Errorf("restart requires explicit DPU down states")
	}
	for _, state := range p.DpuReadyStates {
		if slices.Contains(p.DpuDownStates, state) || slices.Contains(p.TerminalStates, state) {
			return fmt.Errorf("DPU ready states must not also be down or terminal states")
		}
	}
	for _, state := range p.HostReadyStates {
		if slices.Contains(p.TerminalStates, state) {
			return fmt.Errorf("host ready states must not also be terminal states")
		}
	}
	if p.Timeout <= 0 || p.Timeout > 24*time.Hour || p.PollInterval < time.Second || p.StableFor < p.PollInterval ||
		p.StableFor >= p.Timeout || p.MaxHealthAge < p.PollInterval || p.MaxHealthAge > p.Timeout || p.MaxReadFailures < 1 || p.MaxReadFailures > 10 {
		return fmt.Errorf("policy requires a timeout up to 24h, poll interval >=1s, poll <= stable_for < timeout, poll <= max_health_age <= timeout, and 1..10 read failures")
	}
	return nil
}

// DpuRecoverySample is a complete read-only snapshot of the protected host
// and every DPU in the requested recovery scope. The tracker needs evidence
// from the full scope so one healthy DPU cannot mask another DPU's pending
// work, incorrect firmware, or unhealthy state when completing the host claim.
type DpuRecoverySample struct {
	HostState string
	Dpus      []DpuRecoveryDpu
}

// DpuRecoveryDpu preserves authoritative lifecycle, health, inventory, and
// pending-request metadata so cached or unrelated work cannot prove recovery.
type DpuRecoveryDpu struct {
	ID                 string
	State              string
	ObservedAt         time.Time
	Pending            bool
	PendingRequestedAt time.Time
	PendingInitiatedAt time.Time
	PendingFirmware    bool
	HealthReports      []*MachineHealthReport
	Versions           map[string]string
}

type dpuRecoveryTracker struct {
	down          map[string]bool
	pending       map[string]bool
	firstHealthy  time.Time
	lastHealthy   time.Time
	healthResetAt time.Time
	coreTimes     map[string]time.Time
	reportTimes   map[string]time.Time
}

func (t *dpuRecoveryTracker) resetHealth(now time.Time) {
	if now.After(t.healthResetAt) {
		t.healthResetAt = now
	}
	t.firstHealthy = time.Time{}
	t.lastHealthy = time.Time{}
}

func (t *dpuRecoveryTracker) observe(sample *DpuRecoverySample, args DpuRecoveryArgs, started, now time.Time) (bool, string) {
	p := args.Policy
	if t.coreTimes == nil {
		t.coreTimes = make(map[string]time.Time)
		t.reportTimes = make(map[string]time.Time)
	}
	if t.down == nil {
		t.down = make(map[string]bool)
		t.pending = make(map[string]bool)
	}
	if slices.Contains(p.TerminalStates, sample.HostState) {
		t.resetHealth(now)
		return false, "terminal_state"
	}
	ready := slices.Contains(p.HostReadyStates, sample.HostState)
	reason := "host_not_ready"
	// Use the oldest required report as the stable-window clock. Polling a
	// cached report repeatedly must never extend the verified health interval.
	oldest := now
	for _, dpu := range sample.Dpus {
		if slices.Contains(p.TerminalStates, dpu.State) {
			t.resetHealth(now)
			return false, "terminal_state"
		}
		if slices.Contains(p.DpuDownStates, dpu.State) && !dpu.ObservedAt.Before(started) &&
			!dpu.ObservedAt.After(now) && now.Sub(dpu.ObservedAt) < p.MaxHealthAge {
			t.down[dpu.ID] = true
		}
		if args.Action == "firmware" && dpu.Pending {
			r := args.FirmwareRequest
			if r.Preservation != nil {
				original, ok := r.RepairPending[dpu.ID]
				if !ok || !dpu.PendingRequestedAt.Equal(original.RequestedAt) || dpu.PendingInitiatedAt.After(now) {
					t.resetHealth(now)
					return false, "unmatched_reprovision_request"
				}
				// A parked old request is not evidence that this Restart ran.
				if dpu.PendingInitiatedAt.After(original.InitiatedAt) && !dpu.PendingInitiatedAt.Before(r.SubmittedAt) {
					t.pending[dpu.ID] = true
				}
			} else if !dpu.PendingFirmware || dpu.PendingRequestedAt.IsZero() || dpu.PendingRequestedAt.Before(r.SubmittedAt) ||
				dpu.PendingRequestedAt.After(r.AcceptedAt) || dpu.PendingRequestedAt.After(now) {
				t.resetHealth(now)
				return false, "unmatched_reprovision_request"
			} else {
				t.pending[dpu.ID] = true
			}
		}
		if !slices.Contains(p.DpuReadyStates, dpu.State) {
			ready = false
			reason = "dpu_not_ready"
		}
		if args.Action == "restart" && !t.down[dpu.ID] {
			ready = false
			reason = "down_transition_not_observed"
		}
		if args.Action == "firmware" {
			if !t.pending[dpu.ID] {
				ready = false
				reason = "reprovision_not_observed"
			}
			if dpu.Pending {
				ready = false
				reason = "reprovision_pending"
			}
			for _, name := range workflow.DeterministicKeys(args.ExpectedVersions) {
				want := args.ExpectedVersions[name]
				if got, ok := dpu.Versions[name]; !ok || got != want {
					ready = false
					reason = "version_mismatch"
				}
			}
		}
		if !freshRecoveryTime(dpu.ObservedAt, started, now, p.MaxHealthAge) {
			ready = false
			reason = "stale_dpu_observation"
		} else if !t.acceptTime(t.coreTimes, dpu.ID, dpu.ObservedAt, p.MaxHealthAge, now) {
			ready = false
			reason = "out_of_order_dpu_observation"
		}
		if dpu.ObservedAt.Before(oldest) {
			oldest = dpu.ObservedAt
		}
		var required *MachineHealthReport
		for _, report := range dpu.HealthReports {
			if report == nil {
				ready = false
				reason = "missing_health_report"
				continue
			}
			if len(report.Alerts) != 0 {
				ready = false
				reason = "health_alerts"
			}
			if report.Source == p.HealthSource {
				if required != nil {
					t.resetHealth(now)
					return false, "ambiguous_health_source"
				}
				required = report
			}
		}
		if required == nil {
			ready = false
			reason = "missing_health_source"
			continue
		}
		observed, err := time.Parse(time.RFC3339Nano, required.ObservedAt)
		if err != nil || !freshRecoveryTime(observed, started, now, p.MaxHealthAge) {
			ready = false
			reason = "stale_health_report"
		} else if !t.acceptTime(t.reportTimes, dpu.ID, observed, p.MaxHealthAge, now) {
			ready = false
			reason = "out_of_order_health_report"
		}
		if observed.Before(oldest) {
			oldest = observed
		}
		for _, id := range p.RequiredProbes {
			found := false
			for _, probe := range required.Successes {
				if probe != nil && probe.ID == id {
					found = true
				}
			}
			if !found {
				ready = false
				reason = "missing_health_probe"
			}
		}
	}
	if !ready || len(sample.Dpus) != len(args.DpuMachineIDs) {
		t.resetHealth(now)
		return false, reason
	}
	if !t.lastHealthy.IsZero() && (oldest.Before(t.lastHealthy) || oldest.Sub(t.lastHealthy) > p.MaxHealthAge) {
		t.resetHealth(now)
	}
	// Reports cached before an interruption cannot establish a new stable
	// interval, even if they still pass the normal freshness check.
	if !oldest.After(t.healthResetAt) {
		return false, "health_observation_before_reset"
	}
	if t.firstHealthy.IsZero() {
		t.firstHealthy = oldest
	}
	t.lastHealthy = oldest
	if oldest.Sub(t.firstHealthy) >= p.StableFor {
		return true, "stable_health"
	}
	return false, "health_stabilizing"
}

func freshRecoveryTime(observed, started, now time.Time, maxAge time.Duration) bool {
	return observed.After(started) && !observed.After(now) && now.Sub(observed) < maxAge
}

func (t *dpuRecoveryTracker) acceptTime(last map[string]time.Time, id string, observed time.Time, maxGap time.Duration, now time.Time) bool {
	previous := last[id]
	if observed.Before(previous) {
		return false
	}
	if !previous.IsZero() && observed.Sub(previous) > maxGap {
		t.resetHealth(now)
	}
	last[id] = observed
	return true
}
