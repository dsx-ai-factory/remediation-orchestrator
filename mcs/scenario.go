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
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Scenario describes one simulated fault and the actions that can change it.
type Scenario struct {
	BaseDir             string                 `toml:"-"`
	ID                  string                 `toml:"id"`
	Tags                []string               `toml:"tags"`
	InitialState        StateID                `toml:"initial_state"`
	OutcomeMode         OutcomeMode            `toml:"outcome_mode"`
	Seed                int64                  `toml:"seed"`
	UnmatchedCommand    UnmatchedCommandPolicy `toml:"unmatched_command"`
	RecoveryProbability *float64               `toml:"recovery_probability"`
	FailingChecks       []string               `toml:"failing_checks"`
	TotalChecks         int                    `toml:"total_checks"`
	NodeState           NodeTemplate           `toml:"node_state"`
	Commands            map[string]CommandMode `toml:"commands"`
	Samples             []Sample               `toml:"sample"`
	Actions             []Action               `toml:"action"`
}

type NodeTemplate struct {
	SlurmState    SlurmState           `toml:"slurm_state"`
	SlurmFlags    []SlurmFlag          `toml:"slurm_flags"`
	PoweredOff    bool                 `toml:"powered_off"`
	DrainReason   string               `toml:"drain_reason"`
	Partitions    []string             `toml:"partitions"`
	GPUCount      int                  `toml:"gpu_count"`
	GPUModel      string               `toml:"gpu_model"`
	FaultedGPUs   []int                `toml:"faulted_gpus"`
	Faults        []Fault              `toml:"fault"`
	FailingChecks []string             `toml:"failing_checks"`
	FailedDetail  []HealthcheckFailure `toml:"failed_detail"`
	Reservations  []string             `toml:"reservations"`
}

type Sample struct {
	Command string  `toml:"command"`
	State   StateID `toml:"state"`
	Phase   StateID `toml:"phase"`
	Path    string  `toml:"path"`
}

func LoadScenarioConfig(path string) (*Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read scenario config: %w", err)
	}
	scenario, err := ParseScenarioConfig(data)
	if err != nil {
		return nil, err
	}
	scenario.BaseDir = filepath.Dir(path)
	return scenario, nil
}

func ParseScenarioConfig(data []byte) (*Scenario, error) {
	var scenario Scenario
	if err := toml.Unmarshal(data, &scenario); err != nil {
		return nil, fmt.Errorf("parse scenario config: %w", err)
	}
	scenario.Normalize()
	if err := scenario.Validate(); err != nil {
		return nil, err
	}
	return &scenario, nil
}

func (s *Scenario) Normalize() {
	if s == nil {
		return
	}
	if len(s.NodeState.FailingChecks) == 0 && len(s.FailingChecks) > 0 {
		s.NodeState.FailingChecks = append([]string(nil), s.FailingChecks...)
	}
	if s.UnmatchedCommand == "" {
		s.UnmatchedCommand = UnmatchedCommandSilentSuccess
	}
	if s.OutcomeMode == "" {
		s.OutcomeMode = OutcomeModeFixedSuccess
	}
}

func (s *Scenario) Validate() error {
	if s == nil {
		return fmt.Errorf("scenario is nil")
	}
	if s.ID == "" {
		return fmt.Errorf("scenario id is required")
	}
	if s.InitialState == "" {
		return fmt.Errorf("scenario initial_state is required")
	}
	if s.RecoveryProbability != nil && (*s.RecoveryProbability < 0 || *s.RecoveryProbability > 1) {
		return fmt.Errorf("scenario %q recovery_probability must be between 0 and 1", s.ID)
	}
	for _, fault := range s.NodeState.Faults {
		if fault.ID == "" {
			return fmt.Errorf("scenario %q has a fault without an id", s.ID)
		}
	}
	for i, action := range s.Actions {
		if action.Name == "" {
			return fmt.Errorf("scenario %q action %d has empty name", s.ID, i)
		}
		if action.Kind == "" {
			return fmt.Errorf("scenario %q action %q has empty kind", s.ID, action.Name)
		}
		if action.To == "" {
			return fmt.Errorf("scenario %q action %q has empty to state", s.ID, action.Name)
		}
		if action.SuccessProbability != nil && (*action.SuccessProbability < 0 || *action.SuccessProbability > 1) {
			return fmt.Errorf("scenario %q action %q success_probability must be between 0 and 1", s.ID, action.Name)
		}
		for _, fault := range action.AddFaults {
			if fault.ID == "" {
				return fmt.Errorf("scenario %q action %q adds a fault without an id", s.ID, action.Name)
			}
		}
		for _, fault := range action.OnSuccess.AddFaults {
			if fault.ID == "" {
				return fmt.Errorf("scenario %q action %q on_success adds a fault without an id", s.ID, action.Name)
			}
		}
		for _, fault := range action.OnFailure.AddFaults {
			if fault.ID == "" {
				return fmt.Errorf("scenario %q action %q on_failure adds a fault without an id", s.ID, action.Name)
			}
		}
	}
	return nil
}

func (s *Scenario) CommandMode(command string) (CommandMode, bool) {
	var (
		bestPattern string
		bestMode    CommandMode
	)
	lowerCommand := strings.ToLower(command)
	for pattern, mode := range s.Commands {
		lowerPattern := strings.ToLower(pattern)
		if strings.Contains(lowerCommand, lowerPattern) && len(lowerPattern) > len(bestPattern) {
			bestPattern = pattern
			bestMode = mode
		}
	}
	return bestMode, bestPattern != ""
}

func (s *Scenario) SampleFor(command string, state StateID) (Sample, bool) {
	var best Sample
	lowerCommand := strings.ToLower(command)
	for _, sample := range s.Samples {
		sampleState := sample.State
		if sampleState == "" {
			sampleState = sample.Phase
		}
		if sampleState != "" && sampleState != state {
			continue
		}
		if strings.Contains(lowerCommand, strings.ToLower(sample.Command)) && len(sample.Command) > len(best.Command) {
			best = sample
		}
	}
	return best, best.Command != ""
}
