// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mockstore

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

// Blue-Green Deployment Mock Implementations

// GetScriptVersionConfig retrieves the configuration for a specific script version
func (ms *MockStore) GetScriptVersionConfig(ctx context.Context, scriptID uuid.UUID) (*store.ScriptVersionConfig, error) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()

	config, exists := ms.versionConfigs[scriptID]
	if !exists {
		return nil, fmt.Errorf("script version config not found")
	}
	return config, nil
}

func (ms *MockStore) GetActiveWorkflowCountForScript(ctx context.Context, scriptID uuid.UUID) (int, error) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()

	// Mock doesn't track active workflows
	return 0, nil
}

func (ms *MockStore) GetStableAndLatestVersions(ctx context.Context, scriptName string) (stable *store.ScriptVersionInfo, latest *store.ScriptVersionInfo, err error) {
	ms.mu.RLock()
	defer ms.mu.RUnlock()
	return ms.getStableAndLatestVersionsLocked(scriptName)
}

// getStableAndLatestVersionsLocked is the lock-free implementation. Caller must hold mu.
func (ms *MockStore) getStableAndLatestVersionsLocked(scriptName string) (stable *store.ScriptVersionInfo, latest *store.ScriptVersionInfo, err error) {
	for scriptID, config := range ms.versionConfigs {
		if config.ScriptName != scriptName {
			continue
		}

		// Find the script
		script, exists := ms.scriptIDToScript[scriptID]
		if !exists || script.ArchivedAt != nil {
			continue
		}

		versionInfo := &store.ScriptVersionInfo{
			Script:              script,
			Config:              config,
			ActiveWorkflowCount: 0,
		}

		if config.Designation == store.ScriptVersionDesignationStable {
			stable = versionInfo
		}
		if config.Designation == store.ScriptVersionDesignationLatest {
			latest = versionInfo
		}
	}

	return stable, latest, nil
}

func (ms *MockStore) UpdateVersionTrafficPercentage(ctx context.Context, scriptID uuid.UUID, designation store.ScriptVersionDesignation, percentage int, updatedBy string) error {
	// Validate percentage range
	if percentage < 0 || percentage > 100 {
		return fmt.Errorf("invalid percentage: %d (must be 0-100)", percentage)
	}

	ms.mu.Lock()
	defer ms.mu.Unlock()

	// Get the script to find its name
	script, exists := ms.scriptIDToScript[scriptID]
	if !exists {
		return fmt.Errorf("script not found")
	}

	// Get stable and latest versions
	stable, latest, err := ms.getStableAndLatestVersionsLocked(script.Name)
	if err != nil {
		return fmt.Errorf("failed to get stable and latest versions: %w", err)
	}

	var complementDesignation store.ScriptVersionDesignation
	var complementVersion *store.ScriptVersionInfo
	if designation == store.ScriptVersionDesignationStable {
		complementDesignation = store.ScriptVersionDesignationLatest
		complementVersion = latest
	} else {
		complementDesignation = store.ScriptVersionDesignationStable
		complementVersion = stable
	}

	if complementVersion != nil && complementVersion.Script != nil && complementVersion.Script.ID == scriptID {
		complementVersion = nil
	}

	// When setting stable (blue), always look up the actual latest version.
	// An existing green config may point to a stale version if a newer script
	// was uploaded since the last designation.
	if designation == store.ScriptVersionDesignationStable {
		complementVersion = nil
		latestScript, err := ms.getLatestVersionOfScriptLocked(script.Name)
		if err == nil && latestScript != nil && latestScript.ID != scriptID {
			complementVersion = &store.ScriptVersionInfo{
				Script: latestScript,
			}
		}
	}

	if (complementVersion == nil || complementVersion.Script == nil) && designation == store.ScriptVersionDesignationLatest && percentage < 100 {
		return fmt.Errorf("complement version not found and percentage (%d%%) is less than 100", percentage)
	}

	// Delete existing configs for this script name
	for id, config := range ms.versionConfigs {
		if config.ScriptName == script.Name {
			delete(ms.versionConfigs, id)
		}
	}

	// Insert new config for target version
	ms.versionConfigs[scriptID] = &store.ScriptVersionConfig{
		ScriptID:          scriptID,
		ScriptName:        script.Name,
		Designation:       designation,
		TrafficPercentage: percentage,
		UpdatedBy:         updatedBy,
		UpdatedAt:         time.Now(),
	}

	// Insert complement config if it exists
	if complementVersion != nil && complementVersion.Script != nil {
		ms.versionConfigs[complementVersion.Script.ID] = &store.ScriptVersionConfig{
			ScriptID:          complementVersion.Script.ID,
			ScriptName:        complementVersion.Script.Name,
			Designation:       complementDesignation,
			TrafficPercentage: 100 - percentage,
			UpdatedBy:         updatedBy,
			UpdatedAt:         time.Now(),
		}
	}

	return nil
}

// GetRecentWorkflowDistribution returns workflow start counts (mock doesn't track this)
func (ms *MockStore) GetRecentWorkflowDistribution(ctx context.Context, scriptName string, stableID, latestID uuid.UUID, lookbackCount int) (stableCount, latestCount int, err error) {
	// Mock implementation: return even distribution for testing
	return 50, 50, nil
}

// ClearStableDesignation removes all blue/green designations for the script
func (ms *MockStore) ClearStableDesignation(ctx context.Context, scriptName string, updatedBy string) error {
	ms.mu.Lock()
	defer ms.mu.Unlock()

	for id, config := range ms.versionConfigs {
		if config.ScriptName == scriptName {
			delete(ms.versionConfigs, id)
		}
	}
	return nil
}
