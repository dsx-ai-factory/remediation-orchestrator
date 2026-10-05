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
	"hash/fnv"
	"strings"
)

type Action struct {
	Name               string     `toml:"name"`
	Kind               ActionKind `toml:"kind"`
	From               []StateID  `toml:"from"`
	To                 StateID    `toml:"to"`
	Service            string     `toml:"service"`
	SuccessProbability *float64   `toml:"success_probability"`

	CommandsAll      []string   `toml:"commands_all"`
	CommandsAny      []string   `toml:"commands_any"`
	CommandSequences [][]string `toml:"command_sequences"`
	MaxSequenceGap   int        `toml:"max_sequence_gap"`

	RequireFaults           []string    `toml:"require_faults"`
	RequireChecks           []string    `toml:"require_checks"`
	RequireChecksAbsent     []string    `toml:"require_checks_absent"`
	RequireSlurmState       SlurmState  `toml:"require_slurm_state"`
	RequireSlurmFlags       []SlurmFlag `toml:"require_slurm_flags"`
	RequireSlurmFlagsAbsent []SlurmFlag `toml:"require_slurm_flags_absent"`

	SetSlurmState    SlurmState  `toml:"set_slurm_state"`
	SetSlurmFlags    []SlurmFlag `toml:"set_slurm_flags"`
	ClearSlurmFlags  []SlurmFlag `toml:"clear_slurm_flags"`
	DrainReason      string      `toml:"drain_reason"`
	ClearDrainReason bool        `toml:"clear_drain_reason"`

	AddFaults      []Fault  `toml:"add_faults"`
	ClearFaults    []string `toml:"clear_faults"`
	ClearAllFaults bool     `toml:"clear_all_faults"`

	SetFailingChecks []string `toml:"set_failing_checks"`
	ClearChecks      []string `toml:"clear_checks"`
	ClearAllChecks   bool     `toml:"clear_all_checks"`

	AddReservations    []string `toml:"add_reservations"`
	RemoveReservations []string `toml:"remove_reservations"`

	RecordAttempt string `toml:"record_attempt"`
	ClearScenario bool   `toml:"clear_scenario"`

	OnSuccess Effects `toml:"on_success"`
	OnFailure Effects `toml:"on_failure"`
}

type Effects struct {
	To StateID `toml:"to"`

	SetSlurmState    SlurmState  `toml:"set_slurm_state"`
	SetSlurmFlags    []SlurmFlag `toml:"set_slurm_flags"`
	ClearSlurmFlags  []SlurmFlag `toml:"clear_slurm_flags"`
	DrainReason      string      `toml:"drain_reason"`
	ClearDrainReason bool        `toml:"clear_drain_reason"`

	AddFaults      []Fault  `toml:"add_faults"`
	ClearFaults    []string `toml:"clear_faults"`
	ClearAllFaults bool     `toml:"clear_all_faults"`

	SetFailingChecks []string `toml:"set_failing_checks"`
	ClearChecks      []string `toml:"clear_checks"`
	ClearAllChecks   bool     `toml:"clear_all_checks"`

	AddReservations    []string `toml:"add_reservations"`
	RemoveReservations []string `toml:"remove_reservations"`

	RecordAttempt string `toml:"record_attempt"`
	ClearScenario bool   `toml:"clear_scenario"`
}

type ActionResult struct {
	Matched    bool
	Succeeded  bool
	Outcome    ActionOutcome
	Name       string
	Kind       ActionKind
	From       StateID
	To         StateID
	ScenarioID string
}

func stateMatches(from []StateID, current StateID) bool {
	if len(from) == 0 {
		return true
	}
	for _, state := range from {
		if state == "*" || state == current {
			return true
		}
	}
	return false
}

func actionMatchesEvent(node *NodeState, action *Action, event Event) bool {
	if action.Kind != "" && action.Kind != event.Kind {
		return false
	}
	if action.Service != "" && action.Service != event.Service {
		return false
	}
	for _, want := range action.CommandsAll {
		if !strings.Contains(event.Command, want) {
			return false
		}
	}
	if len(action.CommandsAny) > 0 {
		matched := false
		for _, want := range action.CommandsAny {
			if strings.Contains(event.Command, want) {
				matched = true
				break
			}
		}
		if !matched {
			if len(action.CommandSequences) > 0 {
				return advanceCommandSequence(node, action, event.Command)
			}
			return false
		}
		return true
	}
	if len(action.CommandSequences) > 0 {
		return advanceCommandSequence(node, action, event.Command)
	}
	return true
}

func advanceCommandSequence(node *NodeState, action *Action, command string) bool {
	if len(action.CommandSequences) == 0 {
		return false
	}
	if node.actionProgress == nil {
		node.actionProgress = make(map[string]int)
	}
	if node.actionProgressGaps == nil {
		node.actionProgressGaps = make(map[string]int)
	}
	for seqIdx, sequence := range action.CommandSequences {
		if len(sequence) == 0 {
			continue
		}
		key := fmt.Sprintf("%s:%d", action.Name, seqIdx)
		progress := node.actionProgress[key]
		if progress > 0 && progress < len(sequence) && !strings.Contains(command, sequence[progress]) {
			gap := node.actionProgressGaps[key] + 1
			if gap > action.MaxSequenceGap {
				delete(node.actionProgress, key)
				delete(node.actionProgressGaps, key)
				progress = 0
			} else {
				node.actionProgressGaps[key] = gap
				continue
			}
		}
		if progress >= len(sequence) {
			continue
		}
		if !strings.Contains(command, sequence[progress]) {
			continue
		}
		progress++
		if progress == len(sequence) {
			delete(node.actionProgress, key)
			delete(node.actionProgressGaps, key)
			return true
		}
		node.actionProgress[key] = progress
		node.actionProgressGaps[key] = 0
	}
	return false
}

func actionGuardMatches(node *NodeState, action *Action) bool {
	if action.RequireSlurmState != "" && node.SlurmState != action.RequireSlurmState {
		return false
	}
	for _, flag := range action.RequireSlurmFlags {
		if !node.SlurmFlags[flag] {
			return false
		}
	}
	for _, flag := range action.RequireSlurmFlagsAbsent {
		if node.SlurmFlags[flag] {
			return false
		}
	}
	for _, faultID := range action.RequireFaults {
		if _, ok := node.Faults[faultID]; !ok {
			return false
		}
	}
	for _, check := range action.RequireChecks {
		if !node.FailingChecks[check] {
			return false
		}
	}
	for _, check := range action.RequireChecksAbsent {
		if node.FailingChecks[check] {
			return false
		}
	}
	return true
}

func resolveActionOutcome(scenario *Scenario, node *NodeState, action *Action, event Event) bool {
	switch scenario.OutcomeMode {
	case OutcomeModeFixedFailure:
		return false
	case OutcomeModeFixedSuccess, "":
		return true
	case OutcomeModeProbabilistic:
	}

	probability := 1.0
	if scenario.RecoveryProbability != nil {
		probability = *scenario.RecoveryProbability
	}
	if action.SuccessProbability != nil {
		probability = *action.SuccessProbability
	}
	if probability <= 0 {
		return false
	}
	if probability >= 1 {
		return true
	}

	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%d:%s:%s:%s:%d", scenario.Seed, node.ID, action.Name, event.Command, totalAttempts(node)+1)
	draw := float64(h.Sum64()%1_000_000) / 1_000_000
	return draw < probability
}

func totalAttempts(node *NodeState) int {
	total := 0
	for _, count := range node.Attempts {
		total += count
	}
	return total
}

func actionSuccessEffects(action *Action) Effects {
	effects := Effects{
		To:                 action.OnSuccess.To,
		SetSlurmState:      action.SetSlurmState,
		SetSlurmFlags:      append([]SlurmFlag(nil), action.SetSlurmFlags...),
		ClearSlurmFlags:    append([]SlurmFlag(nil), action.ClearSlurmFlags...),
		DrainReason:        action.DrainReason,
		ClearDrainReason:   action.ClearDrainReason,
		AddFaults:          append([]Fault(nil), action.AddFaults...),
		ClearFaults:        append([]string(nil), action.ClearFaults...),
		ClearAllFaults:     action.ClearAllFaults,
		SetFailingChecks:   append([]string(nil), action.SetFailingChecks...),
		ClearChecks:        append([]string(nil), action.ClearChecks...),
		ClearAllChecks:     action.ClearAllChecks,
		AddReservations:    append([]string(nil), action.AddReservations...),
		RemoveReservations: append([]string(nil), action.RemoveReservations...),
		RecordAttempt:      action.RecordAttempt,
		ClearScenario:      action.ClearScenario,
	}
	return mergeEffects(effects, action.OnSuccess)
}

func mergeEffects(base, override Effects) Effects {
	if override.To != "" {
		base.To = override.To
	}
	if override.SetSlurmState != "" {
		base.SetSlurmState = override.SetSlurmState
	}
	if len(override.SetSlurmFlags) > 0 {
		base.SetSlurmFlags = append(base.SetSlurmFlags, override.SetSlurmFlags...)
	}
	if len(override.ClearSlurmFlags) > 0 {
		base.ClearSlurmFlags = append(base.ClearSlurmFlags, override.ClearSlurmFlags...)
	}
	if override.DrainReason != "" {
		base.DrainReason = override.DrainReason
	}
	if override.ClearDrainReason {
		base.ClearDrainReason = true
	}
	if len(override.AddFaults) > 0 {
		base.AddFaults = append(base.AddFaults, override.AddFaults...)
	}
	if len(override.ClearFaults) > 0 {
		base.ClearFaults = append(base.ClearFaults, override.ClearFaults...)
	}
	if override.ClearAllFaults {
		base.ClearAllFaults = true
	}
	if len(override.SetFailingChecks) > 0 {
		base.SetFailingChecks = append(base.SetFailingChecks, override.SetFailingChecks...)
	}
	if len(override.ClearChecks) > 0 {
		base.ClearChecks = append(base.ClearChecks, override.ClearChecks...)
	}
	if override.ClearAllChecks {
		base.ClearAllChecks = true
	}
	if len(override.AddReservations) > 0 {
		base.AddReservations = append(base.AddReservations, override.AddReservations...)
	}
	if len(override.RemoveReservations) > 0 {
		base.RemoveReservations = append(base.RemoveReservations, override.RemoveReservations...)
	}
	if override.RecordAttempt != "" {
		base.RecordAttempt = override.RecordAttempt
	}
	if override.ClearScenario {
		base.ClearScenario = true
	}
	return base
}

func applyEffects(node *NodeState, effects Effects, defaultTo StateID) (StateID, error) {
	to := defaultTo
	if effects.To != "" {
		to = effects.To
	}
	if to != "" {
		node.State = to
	}

	if effects.SetSlurmState != "" {
		node.SlurmState = effects.SetSlurmState
		if effects.SetSlurmState == SlurmDrained {
			setSlurmFlag(node, SlurmFlagDrain)
		}
		if effects.SetSlurmState == SlurmIdle {
			clearSlurmFlag(node, SlurmFlagDrain)
		}
	}
	for _, flag := range effects.SetSlurmFlags {
		setSlurmFlag(node, flag)
	}
	for _, flag := range effects.ClearSlurmFlags {
		clearSlurmFlag(node, flag)
	}
	if effects.ClearDrainReason {
		node.DrainReason = ""
	}
	if effects.DrainReason != "" {
		node.DrainReason = effects.DrainReason
	}

	if effects.ClearAllFaults {
		node.Faults = make(map[string]Fault)
		node.FaultedGPUs = make(map[int]bool)
	}
	if node.Faults == nil {
		node.Faults = make(map[string]Fault)
	}
	clearedGPUFault := false
	for _, faultID := range effects.ClearFaults {
		if fault, ok := node.Faults[faultID]; ok && IsGPUFault(fault) {
			clearedGPUFault = true
		}
		delete(node.Faults, faultID)
	}
	for _, fault := range effects.AddFaults {
		if fault.ID == "" {
			return "", fmt.Errorf("cannot add fault with empty id")
		}
		node.Faults[fault.ID] = fault
	}
	// FaultedGPUs carries no per-fault attribution, so the rendered GPU surface
	// clears when the last GPU fault does -- otherwise nvidia-smi keeps showing
	// ERR GPUs after a scenario declares the fault repaired.
	if clearedGPUFault && !hasGPUFault(node.Faults) {
		node.FaultedGPUs = make(map[int]bool)
	}

	if effects.ClearAllChecks {
		node.FailingChecks = make(map[string]bool)
		node.FailedDetails = make(map[string]HealthcheckFailure)
	}
	if node.FailingChecks == nil {
		node.FailingChecks = make(map[string]bool)
	}
	if node.FailedDetails == nil {
		node.FailedDetails = make(map[string]HealthcheckFailure)
	}
	for _, check := range effects.ClearChecks {
		delete(node.FailingChecks, check)
		delete(node.FailedDetails, check)
	}
	for _, check := range effects.SetFailingChecks {
		node.FailingChecks[check] = true
	}

	if node.Reservations == nil {
		node.Reservations = make(map[string]bool)
	}
	for _, reservation := range effects.AddReservations {
		node.Reservations[reservation] = true
	}
	for _, reservation := range effects.RemoveReservations {
		delete(node.Reservations, reservation)
	}

	if effects.RecordAttempt != "" {
		if node.Attempts == nil {
			node.Attempts = make(map[string]int)
		}
		node.Attempts[effects.RecordAttempt]++
	}
	if effects.ClearScenario {
		node.ScenarioID = ""
		node.State = ""
		node.actionProgress = make(map[string]int)
		node.actionProgressGaps = make(map[string]int)
	}
	return to, nil
}

func hasGPUFault(faults map[string]Fault) bool {
	for _, fault := range faults {
		if IsGPUFault(fault) {
			return true
		}
	}
	return false
}
