// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import (
	"fmt"
	"strings"
	"time"
)

// CheckFirmwareUnique reports the first component instance that appears more than once
// in one Target's firmware list. The schema cannot enforce this, because JSON Schema's
// uniqueItems compares whole entries and so accepts one GPU listed at two versions.
func CheckFirmwareUnique(entries []FirmwareEntry) error {
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		var idType, id string
		if entry.ComponentIdentifier != nil {
			idType, id = entry.ComponentIdentifier.TargetIDType, entry.ComponentIdentifier.TargetID
		}
		key := entry.Component + "\x00" + idType + "\x00" + id
		if seen[key] {
			if entry.ComponentIdentifier == nil {
				return fmt.Errorf("firmware %s appears twice", entry.Component)
			}
			return fmt.Errorf("firmware %s %s (%s) appears twice", entry.Component, id, idType)
		}
		seen[key] = true
	}
	return nil
}

// Validate checks the snapshot boundaries before writing or consuming metadata.
func (m *Metadata) Validate() error {
	if m == nil {
		return nil
	}
	if len(m.Snapshots) == 0 {
		return fmt.Errorf("metadata requires at least one snapshot")
	}
	for i, s := range m.Snapshots {
		if _, err := time.Parse(time.RFC3339, s.CollectedAt); err != nil {
			return fmt.Errorf("metadata snapshot %d collected_at: %w", i, err)
		}
		if s.Collector != nil && strings.TrimSpace(s.Collector.Name) == "" {
			return fmt.Errorf("metadata snapshot %d collector requires a name", i)
		}
		for j, t := range s.Targets {
			if err := CheckFirmwareUnique(t.Firmware); err != nil {
				return fmt.Errorf("metadata snapshot %d target %d: %w", i, j, err)
			}
		}
	}
	return nil
}
