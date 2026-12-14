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
		if s.Execution != nil {
			if err := validateSoftware(s.Execution.Software); err != nil {
				return fmt.Errorf("metadata snapshot %d execution: %w", i, err)
			}
		}
		for j, t := range s.Targets {
			if err := t.validate(); err != nil {
				return fmt.Errorf("metadata snapshot %d target %d: %w", i, j, err)
			}
		}
	}
	return nil
}

// Validate the typed metadata directly because dispatch builders run during workflow replay.
func (t TargetMetadata) validate() error {
	switch t.Target.TargetType {
	case TargetTypeNode, TargetTypeGPU, TargetTypeDPU, TargetTypeLink, TargetTypeRack, TargetTypeDomain, TargetTypeCluster, TargetTypeSite, TargetTypeFabric, TargetTypeOther:
	default:
		return fmt.Errorf("unknown target_type %q", t.Target.TargetType)
	}
	if len(t.Target.TargetIdentifiers) == 0 {
		return fmt.Errorf("target_identifiers requires at least one identifier")
	}
	seen := make(map[TargetIdentifier]bool, len(t.Target.TargetIdentifiers))
	for _, id := range t.Target.TargetIdentifiers {
		if err := id.validateNamespace(); err != nil {
			return err
		}
		if seen[id] {
			return fmt.Errorf("duplicate target identifier %q (%s)", id.TargetID, id.TargetIDType)
		}
		seen[id] = true
	}
	if parent := t.Target.ParentTargetIdentifier; parent != nil {
		if err := parent.validateNamespace(); err != nil {
			return fmt.Errorf("parent_target_identifier: %w", err)
		}
	}
	if err := validateSoftware(t.Software); err != nil {
		return err
	}
	for i, f := range t.Firmware {
		if err := f.validate(); err != nil {
			return fmt.Errorf("firmware entry %d: %w", i, err)
		}
	}
	return CheckFirmwareUnique(t.Firmware)
}

func (id TargetIdentifier) validateNamespace() error {
	if strings.TrimSpace(id.TargetID) == "" {
		return fmt.Errorf("target_id requires a nonblank value")
	}
	switch id.TargetIDType {
	case TargetIDTypeHostname, TargetIDTypeSerialNumber, TargetIDTypeAssetTag, TargetIDTypeRegistryID, TargetIDTypeUUID, TargetIDTypeFWClass, TargetIDTypeMACAddress, TargetIDTypeIPAddress, TargetIDTypePCIBusID, TargetIDTypeInstanceID, TargetIDTypeName, TargetIDTypeOther:
		return nil
	default:
		return fmt.Errorf("unknown target_id_type %q", id.TargetIDType)
	}
}

func validateSoftware(entries []SoftwareEntry) error {
	for i, e := range entries {
		if strings.TrimSpace(e.Name) == "" || strings.TrimSpace(e.Version) == "" {
			return fmt.Errorf("software entry %d requires a nonblank name and version", i)
		}
	}
	return nil
}

func (f FirmwareEntry) validate() error {
	if strings.TrimSpace(f.Version) == "" {
		return fmt.Errorf("firmware version must be nonblank")
	}
	switch f.Component {
	case FirmwareComponentBIOS, FirmwareComponentBMC, FirmwareComponentCPLD, FirmwareComponentOther:
	case FirmwareComponentGPUVBIOS, FirmwareComponentGPUGSP, FirmwareComponentGPUInfoROMIMG, FirmwareComponentGPUInfoROMOEM, FirmwareComponentGPUInfoROMECC, FirmwareComponentGPUInfoROMPWR, FirmwareComponentNIC, FirmwareComponentDPU, FirmwareComponentNVSwitch, FirmwareComponentNVMe:
		if f.ComponentIdentifier == nil {
			return fmt.Errorf("%s requires component_identifier", f.Component)
		}
	default:
		return fmt.Errorf("unknown firmware component %q", f.Component)
	}
	if id := f.ComponentIdentifier; id != nil {
		if strings.TrimSpace(id.TargetID) == "" {
			return fmt.Errorf("component_identifier requires a nonblank target_id")
		}
		return id.validateNamespace()
	}
	return nil
}
