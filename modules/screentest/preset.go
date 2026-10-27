// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"errors"
	"fmt"
)

type PhaseSettings struct {
	// Random grouping settings (phase_type: "fpt_random")
	GroupSize   *int  `json:"group_size,omitempty"`   // Number of nodes per group
	AllowUneven *bool `json:"allow_uneven,omitempty"` // Allow the last group to have fewer nodes

	// Regex grouping settings (phase_type: "regex")
	Pattern    *string `json:"pattern,omitempty"`     // Regex pattern with capture groups
	GroupIndex *int    `json:"group_index,omitempty"` // Which capture group to use (1-based)

	// Individual and Single phases have no settings
}

// Generates a string map of the phase settings
func (ps *PhaseSettings) ToStringMap() (map[string]any, error) {
	jsonBytes, err := json.Marshal(ps)
	if err != nil {
		return nil, err
	}
	result := make(map[string]any)
	err = json.Unmarshal(jsonBytes, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

type PresetPhase struct {
	Name          string        `json:"name"`
	PhaseType     string        `json:"phase_type"`
	PhaseSettings PhaseSettings `json:"phase_settings"`
}

type PresetConfig struct {
	Phases           []PresetPhase `json:"phases"`
	MaxParallelTests *int          `json:"max_parallel_tests,omitempty"`
}

// Validate ensures the phase configuration is valid for its type
func (phase *PresetPhase) Validate() error {
	switch phase.PhaseType {
	case "fpt_random":
		if phase.PhaseSettings.GroupSize == nil || *phase.PhaseSettings.GroupSize < 1 {
			return errors.New("random phase requires group_size >= 1")
		}
	case "regex":
		if phase.PhaseSettings.Pattern == nil || *phase.PhaseSettings.Pattern == "" {
			return errors.New("regex phase requires non-empty pattern")
		}
		if phase.PhaseSettings.GroupIndex == nil || *phase.PhaseSettings.GroupIndex < 1 {
			return errors.New("regex phase requires group_index >= 1")
		}
	case "individual", "single", "slurm_topology":
		// These phases don't require any settings
	default:
		return fmt.Errorf("unknown phase type: %s", phase.PhaseType)
	}
	return nil
}

func (preset *PresetConfig) Validate() error {
	for _, phase := range preset.Phases {
		if err := phase.Validate(); err != nil {
			return err
		}
	}
	if preset.MaxParallelTests != nil && *preset.MaxParallelTests < 1 {
		return errors.New("max_parallel_tests must be greater than 0")
	}
	return nil
}

func parsePresetConfig(presetConfigJson string) (*PresetConfig, error) {
	if presetConfigJson == "" {
		return nil, fmt.Errorf("preset config JSON is empty")
	}

	// validate the preset JSON
	preset := PresetConfig{}
	if err := json.Unmarshal([]byte(presetConfigJson), &preset); err != nil {
		return nil, fmt.Errorf("error unmarshalling preset JSON: %w", err)
	}

	if err := preset.Validate(); err != nil {
		return nil, fmt.Errorf("invalid preset: %w", err)
	}

	return &preset, nil
}
