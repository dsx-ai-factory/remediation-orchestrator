// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3

import "fmt"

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
