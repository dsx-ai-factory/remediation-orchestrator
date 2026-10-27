// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package datainsight

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/converter"
)

func TestSnapshotConfigBoundary(t *testing.T) {
	for mask := 0; mask < 128; mask++ {
		t.Run(fmt.Sprintf("integration-fields-%07b", mask), func(t *testing.T) {
			cfg := ModuleConfig{ZerobusEndpoint: "https://ingest.example.test"}
			fields := []*string{&cfg.DatabricksWorkspace, &cfg.DatabricksWorkspaceID, &cfg.DatabricksCatalog, &cfg.DatabricksSchema, &cfg.DatabricksClientID, &cfg.DatabricksClientSecret, &cfg.DatabricksPAT}
			for i, field := range fields {
				if mask&(1<<i) != 0 {
					*field = "example"
				}
			}
			// PAT and HTTP path govern eligibility, not config validity.
			wantValid := mask&63 == 63
			if err := cfg.Validate(); (err == nil) != wantValid {
				t.Errorf("Validate() = %v, want valid %v", err, wantValid)
			}
			cfg.ZerobusEndpoint = ""
			if err := cfg.Validate(); err != nil {
				t.Errorf("without endpoint Validate() = %v", err)
			}
		})
	}
	for _, test := range []struct {
		name   string
		target SnapshotTarget
		valid  bool
	}{
		{name: "zero limit", target: SnapshotTarget{Table: "events"}, valid: true},
		{name: "negative limit", target: SnapshotTarget{Table: "events", MaxRows: -1}, valid: true},
		{name: "positive limit and uppercase ordering", target: SnapshotTarget{Table: "events", MaxRows: 3, OrderBy: "ID desc"}, valid: true},
		{name: "invalid table without endpoint", target: SnapshotTarget{Table: "Events"}},
		{name: "invalid ordering without endpoint", target: SnapshotTarget{Table: "events", OrderBy: "id, timestamp"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := ModuleConfig{SnapshotTargets: []SnapshotTarget{test.target}}
			if err := cfg.Validate(); (err == nil) != test.valid {
				t.Errorf("Validate() = %v, want valid %v", err, test.valid)
			}
		})
	}
	cfg := ModuleConfig{Enabled: false}
	cfg.InitDefaults()
	if !cfg.Enabled {
		t.Fatal("false enabled value did not default to true")
	}
}

func TestSnapshotPayloadCompatibility(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	for _, value := range []any{lakehouseSyncArgs{}, &lakehouseSyncResult{}} {
		payload, err := dc.ToPayload(value)
		if err != nil {
			t.Fatal(err)
		}
		if string(payload.Data) != "{}" || string(payload.Metadata["encoding"]) != "json/plain" || len(payload.Metadata) != 1 {
			t.Fatalf("snapshot payload = %+v, want json/plain {}", payload)
		}
		var decoded any
		switch value.(type) {
		case lakehouseSyncArgs:
			decoded = &lakehouseSyncArgs{}
		default:
			decoded = &lakehouseSyncResult{}
		}
		if err := dc.FromPayload(payload, decoded); err != nil {
			t.Fatal(err)
		}
		if reflect.ValueOf(decoded).Elem().IsZero() == false {
			t.Errorf("decoded payload = %+v, want empty value", decoded)
		}
	}
}

func TestSnapshotNoTargetsNeedsNoClients(t *testing.T) {
	mod := &Module{cfg: &ModuleConfig{}, logger: slogt.New(t)}
	result, err := mod.lakehouseSyncActivity(t.Context(), lakehouseSyncArgs{})
	if err != nil || result == nil {
		t.Fatalf("empty snapshot = %v, %v, want empty success without integrations", result, err)
	}
}
