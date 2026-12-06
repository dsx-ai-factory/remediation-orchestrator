// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3_test

import (
	"strings"
	"testing"

	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

func TestCheckFirmwareUnique(t *testing.T) {
	pci := func(id string) *v3.TargetIdentifier {
		return &v3.TargetIdentifier{TargetID: id, TargetIDType: v3.TargetIDTypePCIBusID}
	}
	tests := []struct {
		name    string
		entries []v3.FirmwareEntry
		wantErr bool
	}{
		{name: "no firmware"},
		{name: "one entry", entries: []v3.FirmwareEntry{{Component: v3.FirmwareComponentBIOS, Version: "1.4.2"}}},
		{
			name: "the target's own entry next to a named instance",
			entries: []v3.FirmwareEntry{
				{Component: v3.FirmwareComponentBIOS, Version: "1.4.2"},
				{Component: v3.FirmwareComponentBIOS, Version: "1.4.2", ComponentIdentifier: &v3.TargetIdentifier{TargetID: "backup", TargetIDType: v3.TargetIDTypeName}},
			},
		},
		{
			name: "GPUs with distinct identifiers",
			entries: []v3.FirmwareEntry{
				{Component: v3.FirmwareComponentGPUVBIOS, Version: "96.00.89.00.01", ComponentIdentifier: pci("0000:1b:00.0")},
				{Component: v3.FirmwareComponentGPUVBIOS, Version: "96.00.89.00.02", ComponentIdentifier: pci("0000:1c:00.0")},
			},
		},
		{
			name: "one identifier under two components",
			entries: []v3.FirmwareEntry{
				{Component: v3.FirmwareComponentGPUVBIOS, Version: "96.00.89.00.01", ComponentIdentifier: pci("0000:1b:00.0")},
				{Component: v3.FirmwareComponentNIC, Version: "28.39.1002", ComponentIdentifier: pci("0000:1b:00.0")},
			},
		},
		{
			name: "the target's own entry twice",
			entries: []v3.FirmwareEntry{
				{Component: v3.FirmwareComponentBIOS, Version: "1.4.2"},
				{Component: v3.FirmwareComponentBIOS, Version: "1.4.3"},
			},
			wantErr: true,
		},
		{
			name: "one GPU twice",
			entries: []v3.FirmwareEntry{
				{Component: v3.FirmwareComponentGPUVBIOS, Version: "96.00.89.00.01", ComponentIdentifier: pci("0000:1b:00.0")},
				{Component: v3.FirmwareComponentGPUVBIOS, Version: "96.00.89.00.02", ComponentIdentifier: pci("0000:1b:00.0")},
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := v3.CheckFirmwareUnique(tt.entries)
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "appears twice") {
					t.Errorf("CheckFirmwareUnique() = %v, want an error containing %q", err, "appears twice")
				}
				return
			}
			if err != nil {
				t.Errorf("CheckFirmwareUnique() = %v, want nil", err)
			}
		})
	}
}

func TestMetadataValidateIdentifierValues(t *testing.T) {
	for _, path := range []string{"target", "parent", "firmware"} {
		for _, value := range []struct {
			name string
			id   string
		}{
			{name: "empty"},
			{name: "whitespace", id: " \t\n"},
			{name: "valid", id: "node-a"},
		} {
			t.Run(path+"/"+value.name, func(t *testing.T) {
				id := v3.TargetIdentifier{TargetID: value.id, TargetIDType: v3.TargetIDTypeHostname}
				target := v3.TargetMetadata{Target: v3.Target{
					TargetType:        v3.TargetTypeNode,
					TargetIdentifiers: []v3.TargetIdentifier{{TargetID: "node-a", TargetIDType: v3.TargetIDTypeHostname}},
				}}
				wantErr := "target_id requires a nonblank value"
				switch path {
				case "target":
					target.Target.TargetIdentifiers[0] = id
				case "parent":
					target.Target.ParentTargetIdentifier = &id
					wantErr = "parent_target_identifier: " + wantErr
				case "firmware":
					target.Firmware = []v3.FirmwareEntry{{Component: v3.FirmwareComponentBIOS, Version: "1", ComponentIdentifier: &id}}
					wantErr = "component_identifier requires a nonblank target_id"
				}
				metadata := &v3.Metadata{Snapshots: []v3.MetadataSnapshot{{
					CollectedAt: "2026-09-04T07:00:00Z",
					Targets:     []v3.TargetMetadata{target},
				}}}
				err := metadata.Validate()
				if value.name == "valid" {
					if err != nil {
						t.Fatalf("Validate() = %v, want nil", err)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), wantErr) {
					t.Fatalf("Validate() = %v, want an error containing %q", err, wantErr)
				}
			})
		}
	}
}
