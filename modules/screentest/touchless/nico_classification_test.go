// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"errors"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func classifyNico(t *testing.T, nodes []pipeline.ClaimedNode, grouping *fakeLocations, hostnames []string, unit groupingUnit) ([]NodeClassification, error) {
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
			grouping := &fakeLocations{locations: map[string]topology.NodeLocation{"n1": {DomainName: "dom1", RackName: "rack1"}}}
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
	grouping := &fakeLocations{locations: map[string]topology.NodeLocation{"n1": {DomainName: "dom1"}}}
	_, err := classifyNico(t, []pipeline.ClaimedNode{claimedFixture("S1", "n1", "Hibernating")}, grouping, []string{"n1"}, groupingUnitNode)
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
	got, err := classifyNico(t, nil, &fakeLocations{}, []string{"gone"}, groupingUnitDomain)
	if err != nil || len(got) != 1 || got[0].Launchability != NonLaunchable || got[0].Group != "" || got[0].Hostname != "gone" {
		t.Errorf("ClassifyNodes = %+v, %v, want one non-launchable row with a blank group", got, err)
	}
}

// the engine classifies per phase, and a tick asks the inventory source once
// for the whole population, whichever hostnames each phase names
func TestNicoClassifierAsksTheInventoryOncePerTick(t *testing.T) {
	t.Parallel()
	nodes := []pipeline.ClaimedNode{
		claimedFixture("S2", "n2", nico.InstanceStatusReady),
		claimedFixture("S1", "n1", nico.InstanceStatusReady),
		claimedFixture("S3", "n3", nico.InstanceStatusReady),
	}
	grouping := &fakeLocations{locations: map[string]topology.NodeLocation{"n1": {DomainName: "d1", RackName: "r1"}}}
	classifier := newNicoClassifier(newNicoPopulation(&fakeNicoAPI{nodes: nodes}, "screening", "dh1"), grouping)
	for _, unit := range []groupingUnit{groupingUnitRack, groupingUnitNode, groupingUnitDomain} {
		if _, err := classifier.ClassifyNodes(nil, []string{"n1"}, unit); err != nil {
			t.Fatalf("ClassifyNodes(%s): %v", unit, err)
		}
	}
	got, err := classifier.ClassifyNodes(nil, []string{"n1", "n2"}, groupingUnitNode)
	if err != nil || got[0].Rack != "r1" || got[1].Reason != "no inventory location" {
		t.Fatalf("ClassifyNodes = %+v, %v, want n1 placed and n2 unplaced from the first answer", got, err)
	}
	if len(grouping.asked) != 1 || strings.Join(grouping.asked[0], ",") != "n1,n2,n3" {
		t.Errorf("asked = %v, want one read covering the whole population in sorted order", grouping.asked)
	}
}

func TestNicoInventoryGroupingFailuresRefuseTheClassification(t *testing.T) {
	t.Parallel()
	nodes := []pipeline.ClaimedNode{claimedFixture("S1", "n1", nico.InstanceStatusReady)}
	if _, err := classifyNico(t, nodes, &fakeLocations{err: errors.New("inventory down")}, []string{"n1"}, groupingUnitNode); err == nil || !strings.Contains(err.Error(), "inventory down") {
		t.Errorf("error = %v, want the source's failure carried", err)
	}
}

// an unlisted node is non-launchable whatever the cohort size, so a lone
// unplaced node does not refuse the tick
func TestNicoClassifiesALoneUnplacedNodeNonLaunchableWithoutError(t *testing.T) {
	t.Parallel()
	nodes := []pipeline.ClaimedNode{claimedFixture("S1", "n1", nico.InstanceStatusReady)}
	got, err := classifyNico(t, nodes, &fakeLocations{}, []string{"n1"}, groupingUnitNode)
	if err != nil || len(got) != 1 || got[0].Launchability != NonLaunchable || got[0].Group != "" || got[0].Reason != "no inventory location" {
		t.Errorf("ClassifyNodes = %+v, %v, want one non-launchable row with no error", got, err)
	}
}

// one node missing from the inventory must not stop the tick for the others
func TestNicoClassifiesAnUnplacedNodeNonLaunchableAndKeepsTheRest(t *testing.T) {
	t.Parallel()
	nodes := []pipeline.ClaimedNode{claimedFixture("S1", "n1", nico.InstanceStatusReady), claimedFixture("S2", "n2", nico.InstanceStatusReady)}
	grouping := &fakeLocations{locations: map[string]topology.NodeLocation{"n1": {DomainName: "dom1", RackName: "rack1"}}}
	for _, unit := range []groupingUnit{groupingUnitNode, groupingUnitRack, groupingUnitDomain} {
		got, err := classifyNico(t, nodes, grouping, []string{"n1", "n2"}, unit)
		if err != nil || len(got) != 2 {
			t.Fatalf("unit %s: ClassifyNodes = %+v, %v, want both nodes classified", unit, got, err)
		}
		if got[0].Launchability != Launchable || got[0].Group == "" {
			t.Errorf("unit %s: placed node = %+v, want it launchable in a group", unit, got[0])
		}
		if got[1].Launchability != NonLaunchable || got[1].Group != "" || got[1].Hostname != "n2" || got[1].Reason != "no inventory location" {
			t.Errorf("unit %s: unplaced node = %+v, want non-launchable, blank group, reason %q", unit, got[1], "no inventory location")
		}
	}
}

// a node the provider places without a rack cannot join a rack-grouped phase, but
// it still joins one that groups by domain
func TestNicoClassifiesANodeWithoutTheUnitsLabelNonLaunchable(t *testing.T) {
	t.Parallel()
	nodes := []pipeline.ClaimedNode{claimedFixture("S1", "n1", nico.InstanceStatusReady)}
	grouping := &fakeLocations{locations: map[string]topology.NodeLocation{"n1": {DomainName: "dom1"}}}
	got, err := classifyNico(t, nodes, grouping, []string{"n1"}, groupingUnitRack)
	if err != nil || len(got) != 1 || got[0].Launchability != NonLaunchable || got[0].Group != "" || !strings.Contains(got[0].Reason, "no rack") {
		t.Errorf("rack unit: ClassifyNodes = %+v, %v, want non-launchable with a blank group", got, err)
	}
	got, err = classifyNico(t, nodes, grouping, []string{"n1"}, groupingUnitDomain)
	if err != nil || got[0].Launchability != Launchable || got[0].Group != "dom1" {
		t.Errorf("domain unit: ClassifyNodes = %+v, %v, want launchable in dom1", got, err)
	}
}
