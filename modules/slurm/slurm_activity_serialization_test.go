// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"testing"

	"go.temporal.io/sdk/converter"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
)

func TestCallbackCandidateLegacyArgsRemainEmpty(t *testing.T) {
	dc := converter.GetDefaultDataConverter()
	for _, tc := range []struct {
		name string
		args any
	}{
		{name: "drained nodes", args: getDrainedNodesArgs{}},
		{name: "reserved nodes", args: getReservedNodesArgs{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := dc.ToPayload(tc.args)
			if err != nil {
				t.Fatalf("ToPayload unexpected error: %v", err)
			}
			if got := string(payload.GetData()); got != "{}" {
				t.Fatalf("zero-valued activity arguments serialized as %s, want {}", got)
			}
		})
	}
}

// TestGetNodesWithPaginationArgs_FilterSurvivesConverter guards the real
// failure mode: a node ID filter set on the activity arguments must survive
// the Temporal data converter round-trip. It broke because NodeListFilter's
// state lived in an unexported field that the converter's reflection could not
// see, so the filter deserialized empty and SQLCondition collapsed to "TRUE",
// silently matching every node. This test exercises the production path (the
// real args struct through the default data converter) and is agnostic to how
// NodeListFilter chooses to serialize itself.
func TestGetNodesWithPaginationArgs_FilterSurvivesConverter(t *testing.T) {
	nf, err := slurmutil.NewNodeListFilter("node[01-03]")
	if err != nil {
		t.Fatalf("NewNodeListFilter unexpected error: %v", err)
	}
	args := getNodesWithPaginationArgs{
		NodeFilters: NodeFilters{NodeIDFilter: nf},
	}
	wantCond, _ := nf.SQLCondition("n.node_id", "node_id_filter")

	dc := converter.GetDefaultDataConverter()
	payload, err := dc.ToPayload(args)
	if err != nil {
		t.Fatalf("ToPayload unexpected error: %v", err)
	}
	var round getNodesWithPaginationArgs
	if err := dc.FromPayload(payload, &round); err != nil {
		t.Fatalf("FromPayload unexpected error: %v", err)
	}

	if round.NodeIDFilter == nil {
		t.Fatal("NodeIDFilter is nil after converter round-trip")
	}
	gotCond, _ := round.NodeIDFilter.SQLCondition("n.node_id", "node_id_filter")
	if gotCond != wantCond {
		t.Errorf("after converter round-trip condition = %q, want %q", gotCond, wantCond)
	}
	if gotCond == "TRUE" {
		t.Error("filter was dropped by the converter: condition collapsed to match-all TRUE")
	}
}
