// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for group membership and quorum
package touchless

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func TestGroupMembers(t *testing.T) {
	nodes := []NodeClassification{
		{NodeRef: NodeRef{Hostname: "d1-t1"}, Group: "d1"},
		{NodeRef: NodeRef{Hostname: "d1-t2"}, Group: "d1"},
		{NodeRef: NodeRef{Hostname: "d2-t1"}, Group: "d2"},
		{NodeRef: NodeRef{Hostname: "orphan"}, Group: ""},
	}
	// d1-t3 has left discovery entirely (routed to repair); its label comes
	// from stable membership, not from the discovered set — resolving labels
	// for only the discovered set is what lets a lone survivor advance
	participants := map[string]string{
		"d1-t3": "d1",
		"d1-t1": "d1", // already discovered; must not duplicate
	}
	groups, err := groupMembers(nodes, participants)
	if err != nil {
		t.Fatalf("groupMembers: %v", err)
	}
	if len(groups) != 2 || groups[0].Group != "d1" || groups[1].Group != "d2" {
		t.Fatalf("groups = %+v, want ordered [d1 d2]", groups)
	}
	want := []string{"d1-t1", "d1-t2", "d1-t3"}
	got := groups[0].Members
	if len(got) != len(want) {
		t.Fatalf("d1 members = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("d1 members = %v, want %v", got, want)
		}
	}
}

func TestGoverningOverride(t *testing.T) {
	phase := phaseSpec{Name: "MNST", MinNodes: 16}
	tests := []struct {
		name      string
		group     string
		overrides map[string]int
		want      int
		governs   bool
	}{
		{"lowering override governs", "d1", map[string]int{"d1": 12}, 12, true},
		{"other group's override does not", "d2", map[string]int{"d1": 12}, 0, false},
		{"zero override governs nothing", "d1", map[string]int{"d1": 0}, 0, false},
		{"override at the minimum governs nothing", "d1", map[string]int{"d1": 16}, 16, false},
		{"raising override governs nothing", "d1", map[string]int{"d1": 20}, 20, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, governs := governingThresholdOverride(phase, tt.group, tt.overrides)
			if governs != tt.governs || (governs && got != tt.want) {
				t.Errorf("governingThresholdOverride = (%d, %v), want (%d, %v)", got, governs, tt.want, tt.governs)
			}
		})
	}
}

func TestEffectiveQuorum(t *testing.T) {
	phase := phaseSpec{Name: "MNST", MinNodes: 16}
	if got := effectiveQuorum(phase, "d1", map[string]int{"d1": 12}); got != 12 {
		t.Errorf("threshold override = %d, want 12", got)
	}
	if got := effectiveQuorum(phase, "d2", map[string]int{"d1": 12}); got != 16 {
		t.Errorf("no threshold override = %d, want 16", got)
	}
	// a threshold override is a concession, never a raiser: one above the
	// phase minimum must not block a full group
	if got := effectiveQuorum(phase, "d1", map[string]int{"d1": 20}); got != 16 {
		t.Errorf("raising threshold override = %d, want the phase minimum 16", got)
	}
	if got := effectiveQuorum(phaseSpec{Name: "SNST"}, "d1", nil); got != 1 {
		t.Errorf("floor = %d, want 1", got)
	}
}

func TestGroupMembersRejectsDuplicateDiscovery(t *testing.T) {
	nodes := []NodeClassification{
		{NodeRef: NodeRef{Hostname: "d1-t1"}, Group: "d1"},
		{NodeRef: NodeRef{Hostname: "d1-t1"}, Group: "d1"},
	}
	if _, err := groupMembers(nodes, nil); err == nil {
		t.Error("duplicate discovery accepted instead of failing closed")
	}
}

func TestGroupMembersRejectsBlankParticipantLabel(t *testing.T) {
	nodes := []NodeClassification{{NodeRef: NodeRef{Hostname: "d1-t1"}, Group: "d1"}}
	if _, err := groupMembers(nodes, map[string]string{"d1-t2": ""}); err == nil {
		t.Error("empty participant group label accepted instead of failing closed")
	}
	if _, err := groupMembers(nodes, map[string]string{"d1-t2": "  "}); err == nil {
		t.Error("whitespace participant group label accepted instead of failing closed")
	}
}

// quorum is judged at the gate, so only all-or-nothing demands more than one
func TestLaunchFloor(t *testing.T) {
	tests := []struct {
		name   string
		mode   pipeline.LaunchMode
		cohort int
		want   int
	}{
		{name: "all-or-nothing demands the whole cohort", mode: pipeline.LaunchModeAllOrNothing, cohort: 18, want: 18},
		{name: "available demands one: quorum is judged at the gate", mode: pipeline.LaunchModeAvailable, cohort: 18, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := launchFloor(tt.mode, tt.cohort)
			if err != nil || got != tt.want {
				t.Errorf("launchFloor = (%d, %v), want %d", got, err, tt.want)
			}
		})
	}
	if _, err := launchFloor(pipeline.LaunchMode("HMM"), 4); err == nil {
		t.Error("an unknown launch mode got a floor instead of a refusal")
	}
}

// engine-minted labels are structurally impossible as group names: every one
// carries the marker, which no hostname- or domain-derived label can, so a
// real group can never alias a minted label's condition key and groupMembers
// needs no shadow guard
func TestEngineLabelsAreStructurallyReserved(t *testing.T) {
	minted := []string{
		strayReviewLabel, reconcileBatchLabel,
		"d1" + engineLabelMarker + "d2",
	}
	for _, label := range minted {
		if !engineOwnedLabel(label) {
			t.Errorf("label %q does not carry the engine marker", label)
		}
	}
	for _, label := range []string{"dom-1.cluster", "d1", "rack_07"} {
		if engineOwnedLabel(label) {
			t.Errorf("real-shaped group label %q read as engine-owned", label)
		}
	}
}
