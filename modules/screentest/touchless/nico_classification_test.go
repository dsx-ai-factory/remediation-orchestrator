// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"errors"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func classifyNico(t *testing.T, nodes []pipeline.ClaimedNode, grouping *fakeInventoryGrouping, hostnames []string, unit groupingUnit) ([]NodeClassification, error) {
	t.Helper()
	population := newNicoPopulation(&fakeNicoAPI{nodes: nodes}, "screening", "dh1")
	return newNicoClassifier(population, grouping).ClassifyNodes(nil, hostnames, unit)
}

func TestNicoClassifiesEveryStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status string
		want   Launchability
	}{
		{nico.InstanceStatusReady, Launchable},
		{nico.InstanceStatusPending, Resolving},
		{nico.InstanceStatusProvisioning, Resolving},
		{nico.InstanceStatusConfiguring, Resolving},
		{nico.InstanceStatusUpdating, Resolving},
		{nico.InstanceStatusRebooting, Resolving},
		{nico.InstanceStatusRepairing, Resolving},
		{nico.InstanceStatusError, NonLaunchable},
		{nico.InstanceStatusTerminating, NonLaunchable},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.status, func(t *testing.T) {
			t.Parallel()
			grouping := &fakeInventoryGrouping{locations: map[string]inventoryLocation{"S1": {Domain: "dom1", Rack: "rack1"}}}
			got, err := classifyNico(t, []pipeline.ClaimedNode{claimedFixture("S1", "n1", tc.status)}, grouping, []string{"n1"}, groupingUnitDomain)
			if err != nil || len(got) != 1 {
				t.Fatalf("ClassifyNodes = %v, %v, want one classification", got, err)
			}
			if got[0].Launchability != tc.want || got[0].PlatformState != tc.status || got[0].Group != "dom1" || got[0].Rack != "rack1" {
				t.Errorf("classification = %+v, want %s in group dom1 carrying the status", got[0], tc.want)
			}
			if tc.want == NonLaunchable {
				if got[0].Reason == "" || got[0].ReasonCode != pipeline.ReasonCodeNodeNotEligible {
					t.Errorf("reason = %q, code = %q, want a reason and %q", got[0].Reason, got[0].ReasonCode, pipeline.ReasonCodeNodeNotEligible)
				}
			} else if got[0].Reason != "" || got[0].ReasonCode != "" {
				t.Errorf("reason = %q, code = %q, want neither on a %s node", got[0].Reason, got[0].ReasonCode, tc.want)
			}
		})
	}
}

func TestNicoRefusesAnUnknownStatusByNameAndInstance(t *testing.T) {
	t.Parallel()
	_, err := classifyNico(t, []pipeline.ClaimedNode{claimedFixture("S1", "n1", "Hibernating")}, &fakeInventoryGrouping{}, []string{"n1"}, groupingUnitNode)
	for _, want := range []string{"\"Hibernating\"", "inst-S1", "n1"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want it naming %s", err, want)
		}
	}
}

// a node that left the hall between discovery and classification is unknown,
// and an unknown is never launchable
func TestNicoClassifiesALeaverNonLaunchableWithBlankGroup(t *testing.T) {
	t.Parallel()
	got, err := classifyNico(t, nil, &fakeInventoryGrouping{}, []string{"gone"}, groupingUnitDomain)
	if err != nil || len(got) != 1 || got[0].Launchability != NonLaunchable || got[0].Group != "" || got[0].Hostname != "gone" {
		t.Errorf("ClassifyNodes = %+v, %v, want one non-launchable row with a blank group", got, err)
	}
}

// the engine classifies per phase, and the inventory source is asked once per
// tick for each serial, placed or not
func TestNicoClassifierAsksTheInventoryOncePerSerialPerTick(t *testing.T) {
	t.Parallel()
	nodes := []pipeline.ClaimedNode{claimedFixture("S1", "n1", nico.InstanceStatusReady), claimedFixture("S2", "n2", nico.InstanceStatusReady)}
	grouping := &fakeInventoryGrouping{locations: map[string]inventoryLocation{"S1": {Domain: "d1", Rack: "r1"}}}
	classifier := newNicoClassifier(newNicoPopulation(&fakeNicoAPI{nodes: nodes}, "screening", "dh1"), grouping)
	for _, unit := range []groupingUnit{groupingUnitRack, groupingUnitNode} {
		if _, err := classifier.ClassifyNodes(nil, []string{"n1"}, unit); err != nil {
			t.Fatalf("ClassifyNodes(%s): %v", unit, err)
		}
	}
	got, err := classifier.ClassifyNodes(nil, []string{"n1", "n2"}, groupingUnitNode)
	if err != nil || got[0].Rack != "r1" {
		t.Fatalf("ClassifyNodes = %+v, %v, want n1 placed from the first answer", got, err)
	}
	if _, err = classifier.ClassifyNodes(nil, []string{"n2"}, groupingUnitNode); err != nil {
		t.Fatalf("ClassifyNodes: %v", err)
	}
	if len(grouping.asked) != 2 || strings.Join(grouping.asked[0], ",") != "S1" || strings.Join(grouping.asked[1], ",") != "S2" {
		t.Errorf("asked = %v, want S1 once and then only the unasked S2, never again for unplaced S2", grouping.asked)
	}
}

func TestNicoInventoryGroupingFailuresRefuseTheClassification(t *testing.T) {
	t.Parallel()
	nodes := []pipeline.ClaimedNode{claimedFixture("S1", "n1", nico.InstanceStatusReady)}
	if _, err := classifyNico(t, nodes, &fakeInventoryGrouping{err: errors.New("inventory down")}, []string{"n1"}, groupingUnitNode); err == nil || !strings.Contains(err.Error(), "inventory down") {
		t.Errorf("error = %v, want the source's failure carried", err)
	}
	_, err := classifyNico(t, nodes, &fakeInventoryGrouping{}, []string{"n1"}, groupingUnitRack)
	if err == nil || !strings.Contains(err.Error(), "no rack label") {
		t.Errorf("error = %v, want a node the source cannot place refused for a rack-grouped phase", err)
	}
	// a node-grouped phase needs no place beyond the hostname
	got, err := classifyNico(t, nodes, &fakeInventoryGrouping{}, []string{"n1"}, groupingUnitNode)
	if err != nil || got[0].Group != "n1" {
		t.Errorf("ClassifyNodes = %+v, %v, want the hostname as the group", got, err)
	}
}
