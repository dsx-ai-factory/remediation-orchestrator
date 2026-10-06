// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// --- task run operation and policy values ---
//
// These are the structural parts of a task run request: the operation is a
// one-of, the phase policy is a one-of, and safety gates are a list. Each is
// built by a dedicated constructor binding so a script cannot express a
// combination NICo would reject, and so the flat create_task_run arguments
// stay limited to genuine scalars.

const (
	OperationTypeFirmwareControl = "FirmwareControl"
	OperationTypePowerControl    = "PowerControl"
)

const (
	GateScopeCurrentPhase  = "currentPhase"
	GateScopeCumulativeRun = "cumulativeRun"
)

func isValidGateScope(scope string) bool {
	switch scope {
	case GateScopeCurrentPhase, GateScopeCumulativeRun:
		return true
	default:
		return false
	}
}

// FirmwareOperation is the firmware branch of a task run operation. Version
// carries the same opaque contract as the single-rack and single-tray
// bindings: NICo does not interpret it, and for RMS-backed rack systems it is
// the SOT milestone JSON.
type FirmwareOperation struct {
	Version                string   `json:"version"`
	RuleID                 string   `json:"ruleId,omitempty"`
	OverrideVersionCheck   bool     `json:"overrideVersionCheck,omitempty"`
	OverrideReadinessCheck bool     `json:"overrideReadinessCheck,omitempty"`
	SubTargets             []string `json:"subTargets,omitempty"`
}

func (o *FirmwareOperation) Attrs() scriptrt.StarDict {
	subTargets := make([]interface{}, len(o.SubTargets))
	for i, s := range o.SubTargets {
		subTargets[i] = s
	}
	return scriptrt.StarDict{
		"version":                  scriptrt.MakeStarValue("NICo targeted firmware version", o.Version),
		"rule_id":                  scriptrt.MakeStarValue("Operation Rule Flow pinned for this run", o.RuleID),
		"override_version_check":   scriptrt.MakeStarValue("Whether firmware version checks are overridden for same-version reapplication or a supported downgrade; does not bypass readiness checks", o.OverrideVersionCheck),
		"override_readiness_check": scriptrt.MakeStarValue("Whether readiness checks are bypassed", o.OverrideReadinessCheck),
		"sub_targets":              scriptrt.MakeStarValue("Tray sub-parts to update; empty means the whole bundle", subTargets),
	}
}

// TaskRunOperation names what a run performs. NICo models this as a one-of, so
// exactly one branch is set. ExcludeRunIDs is carried here because NICo nests
// it under operation, though it is not specific to any one branch.
type TaskRunOperation struct {
	Firmware      *FirmwareOperation `json:"firmware,omitempty"`
	ExcludeRunIDs []string           `json:"excludeRunIds,omitempty"`
}

func (o *TaskRunOperation) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"firmware": scriptrt.MakeStarValue("Firmware operation, when this run performs a firmware update", o.Firmware),
		"type":     scriptrt.MakeStarValue("Operation type this run performs", o.Type()),
	}
}

func (o *TaskRunOperation) Type() string {
	if o != nil && o.Firmware != nil {
		return OperationTypeFirmwareControl
	}
	return ""
}

// PhaseCountPolicy splits targets into a number of equally sized phases.
type PhaseCountPolicy struct {
	PhaseCount int `json:"phaseCount"`
}

// PhaseListPolicy sizes each phase explicitly, either as percentages that must
// total 100 or as absolute target counts.
type PhaseListPolicy struct {
	Phases []int `json:"phases"`
}

// PhasePolicy stages a run across multiple phases. NICo models the sizing as a
// one-of, so at most one of Equal, Percentage, and Count is set. Leaving the
// policy off entirely runs a single phase over every target.
type PhasePolicy struct {
	Equal       *PhaseCountPolicy `json:"equal,omitempty"`
	Percentage  *PhaseListPolicy  `json:"percentage,omitempty"`
	Count       *PhaseListPolicy  `json:"count,omitempty"`
	AutoAdvance bool              `json:"autoAdvance,omitempty"`
}

func (p *PhasePolicy) Attrs() scriptrt.StarDict {
	phases := make([]interface{}, 0)
	mode := ""
	switch {
	case p.Equal != nil:
		mode = "equal"
		phases = append(phases, p.Equal.PhaseCount)
	case p.Percentage != nil:
		mode = "percentage"
		for _, v := range p.Percentage.Phases {
			phases = append(phases, v)
		}
	case p.Count != nil:
		mode = "count"
		for _, v := range p.Count.Phases {
			phases = append(phases, v)
		}
	}
	return scriptrt.StarDict{
		"mode":         scriptrt.MakeStarValue("Phase sizing mode: equal, percentage, or count", mode),
		"phases":       scriptrt.MakeStarValue("Phase sizes, or the phase count when mode is equal", phases),
		"auto_advance": scriptrt.MakeStarValue("Whether completed phases advance without pausing at a phase gate", p.AutoAdvance),
	}
}

// FailureRateGate trips when the failure percentage crosses a threshold.
type FailureRateGate struct {
	ThresholdPercent int    `json:"thresholdPercent"`
	Scope            string `json:"scope,omitempty"`
}

// FailureCountGate trips when the absolute number of failures crosses a
// threshold.
type FailureCountGate struct {
	ThresholdCount int    `json:"thresholdCount"`
	Scope          string `json:"scope,omitempty"`
}

// SafetyGate pauses a run when its threshold is crossed. NICo composes gates
// with OR, so any one tripping pauses the run.
type SafetyGate struct {
	FailureRate  *FailureRateGate  `json:"failureRate,omitempty"`
	FailureCount *FailureCountGate `json:"failureCount,omitempty"`
}

func (g *SafetyGate) Attrs() scriptrt.StarDict {
	kind, threshold, scope := "", 0, ""
	switch {
	case g.FailureRate != nil:
		kind, threshold, scope = "failure_rate", g.FailureRate.ThresholdPercent, g.FailureRate.Scope
	case g.FailureCount != nil:
		kind, threshold, scope = "failure_count", g.FailureCount.ThresholdCount, g.FailureCount.Scope
	}
	return scriptrt.StarDict{
		"kind":      scriptrt.MakeStarValue("Gate kind: failure_rate or failure_count", kind),
		"threshold": scriptrt.MakeStarValue("Threshold that trips the gate", threshold),
		"scope":     scriptrt.MakeStarValue("Whether the threshold applies to the current phase or the cumulative run", scope),
	}
}

// safetyPolicy wraps the gate list in the shape NICo expects.
type safetyPolicy struct {
	Gates []*SafetyGate `json:"gates,omitempty"`
}

type conflictRetry struct {
	RetryTimeout      string `json:"retryTimeout,omitempty"`
	InitialRetryDelay string `json:"initialRetryDelay,omitempty"`
	MaxRetryDelay     string `json:"maxRetryDelay,omitempty"`
}

type conflictPolicy struct {
	Retry *conflictRetry `json:"retry,omitempty"`
}

type randomOrdering struct {
	Seed string `json:"seed,omitempty"`
}

type orderingPolicy struct {
	Random *randomOrdering `json:"random,omitempty"`
}

type percentageSelector struct {
	Percent int    `json:"percent"`
	Seed    string `json:"seed,omitempty"`
}

type taskRunSelector struct {
	Percentage *percentageSelector `json:"percentage,omitempty"`
}

type taskRunOptions struct {
	MaxConcurrentTargets int             `json:"maxConcurrentTargets"`
	SafetyPolicy         *safetyPolicy   `json:"safetyPolicy,omitempty"`
	ConflictPolicy       *conflictPolicy `json:"conflictPolicy,omitempty"`
	OrderingPolicy       *orderingPolicy `json:"orderingPolicy,omitempty"`
	PhasePolicy          *PhasePolicy    `json:"phasePolicy,omitempty"`
}

// validatePhasePolicy enforces the rules NICo documents so a script error names
// the constraint rather than surfacing as a 400.
func validatePhasePolicy(p *PhasePolicy) error {
	if p == nil {
		return nil
	}
	set := 0
	for _, present := range []bool{p.Equal != nil, p.Percentage != nil, p.Count != nil} {
		if present {
			set++
		}
	}
	if set > 1 {
		return fmt.Errorf("phase policy must set at most one of equal, percentage, and count")
	}
	if p.Equal != nil && p.Equal.PhaseCount <= 0 {
		return fmt.Errorf("phase_count must be positive, got %d", p.Equal.PhaseCount)
	}
	if p.Percentage != nil {
		total := 0
		for _, phase := range p.Percentage.Phases {
			if phase <= 0 {
				return fmt.Errorf("percentage phases must all be positive, got %v", p.Percentage.Phases)
			}
			total += phase
		}
		if total != 100 {
			return fmt.Errorf("percentage phases must total 100, got %d from %v", total, p.Percentage.Phases)
		}
	}
	if p.Count != nil {
		for _, phase := range p.Count.Phases {
			if phase <= 0 {
				return fmt.Errorf("count phases must all be positive, got %v", p.Count.Phases)
			}
		}
	}
	return nil
}

// validateTaskRunOperation requires exactly one operation branch to be set.
//
// NICo models operation as a one-of and today defines only firmware, but
// operationType already names PowerControl, so this checks the shape rather
// than the branch: adding a second operation means adding it to the count and
// its own constructor, not reworking this.
func validateTaskRunOperation(o *TaskRunOperation) error {
	if o == nil {
		return fmt.Errorf("operation is required; build one with nico.firmware_operation()")
	}
	set := 0
	if o.Firmware != nil {
		set++
	}
	if set != 1 {
		return fmt.Errorf("operation must set exactly one of: firmware")
	}
	if o.Firmware != nil {
		if o.Firmware.Version == "" {
			return fmt.Errorf("firmware operation version is required")
		}
		for _, target := range o.Firmware.SubTargets {
			if !isValidFirmwareTarget(target) {
				return fmt.Errorf("unknown firmware sub-target %q; want one of %v",
					target, firmwareTargetNames())
			}
		}
	}
	return nil
}

func validateSafetyGates(gates []*SafetyGate) error {
	for i, gate := range gates {
		if gate == nil {
			return fmt.Errorf("safety gate %d is nil", i)
		}
		if (gate.FailureRate == nil) == (gate.FailureCount == nil) {
			return fmt.Errorf("safety gate %d must set exactly one of failure rate and failure count", i)
		}
	}
	return nil
}
