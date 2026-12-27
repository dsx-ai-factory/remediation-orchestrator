// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/touchless"
)

// specPhaseFixture is one phase dict the touchless parser loads: it runs its
// own suite, judged and launched per node
func specPhaseFixture(name, role string, onPass, onFail map[string]any) map[string]any {
	phase := map[string]any{
		"name": name, "role": role, "on_pass": onPass,
		"suite":    strings.ToLower(strings.TrimSpace(name)),
		"grouping": map[string]any{"unit": "node"},
		"launch":   map[string]any{"unit": "node"},
	}
	if onFail != nil {
		phase["on_fail"] = onFail
	}
	return phase
}

func failTo(role string) map[string]any {
	return map[string]any{"node": map[string]any{"to_role": role}}
}

func creditFailTo(role string) map[string]any {
	return map[string]any{"node": map[string]any{"to_role": role, "on_return": "credit"}}
}

func passTo(phase, via string) map[string]any {
	return map[string]any{"to": phase, "via": via}
}

func graduateTo(role string) map[string]any {
	return map[string]any{"to_role": role}
}

// touchlessSpecFixture is a spec the touchless parser loads: name, phases, hold
// policy and bindings as given, plus the suite each phase runs and a
// notification channel, which the page never reads
func touchlessSpecFixture(phases []any, holdPolicy, bindings map[string]any) map[string]any {
	suites := map[string]any{}
	for _, phase := range phases {
		name := phase.(map[string]any)["suite"].(string)
		suites[name] = map[string]any{"script_name": "screen.star", "workflow_name": name}
	}
	bindings["notification_channel"] = "example-notifications"
	spec := map[string]any{"name": "e2e_touchless_pipeline", "suites": suites, "phases": phases, "bindings": bindings}
	if holdPolicy != nil {
		spec["hold_policy"] = holdPolicy
	}
	return spec
}

// fourPhaseHoldingRoleSpec routes failures to an awaited role whose owner moves
// nodes on to a holding role no phase routes to, and graduates to a bound role
func fourPhaseHoldingRoleSpec() map[string]any {
	return touchlessSpecFixture(
		[]any{
			specPhaseFixture("SNST", "screening", passTo("MNST", "history"), creditFailTo("failed")),
			specPhaseFixture("MNST", "screening", passTo("MRST", "move"), nil),
			specPhaseFixture("MRST", "multirack", passTo("WLST", "history"), nil),
			specPhaseFixture("WLST", "multirack", graduateTo("healthy"), nil),
		},
		map[string]any{
			"failed":          map[string]any{"wait_seconds": 10800},
			"breakfix_triage": map[string]any{"wait_seconds": 10800},
		},
		map[string]any{
			"role_bindings": map[string]any{
				"screening":       "screening_reservation",
				"multirack":       "multirack_reservation",
				"failed":          "failed_reservation",
				"breakfix_triage": "triage_reservation",
				"healthy":         "healthy_reservation",
			},
			"role_intake_policy": map[string]any{"failed": "quiesced", "breakfix_triage": "none", "healthy": "none"},
		},
	)
}

// twoPhaseNeverHoldReleaseSpec routes every phase's failures to a never-hold
// role and graduates to a release role
func twoPhaseNeverHoldReleaseSpec() map[string]any {
	return touchlessSpecFixture(
		[]any{
			specPhaseFixture("SNST", "screening", passTo("MRST", "history"), failTo("failed")),
			specPhaseFixture("MRST", "screening", graduateTo("healthy"), failTo("failed")),
		},
		map[string]any{"failed": "never"},
		map[string]any{
			"role_bindings":      map[string]any{"screening": "screening_reservation", "failed": "failed_reservation"},
			"release_roles":      []any{"healthy"},
			"role_intake_policy": map[string]any{"failed": "none", "healthy": "none"},
		},
	)
}

// twoFailureRolesSpec fails each phase to an awaited role of its own and
// graduates to a bound role, with the handoff bindings and waits given
func twoFailureRolesSpec(handoffBindings map[string]any, snstWait, mrstWait int) map[string]any {
	roleBindings := map[string]any{"screening": "screening_reservation"}
	for role, binding := range handoffBindings {
		roleBindings[role] = binding
	}
	return touchlessSpecFixture(
		[]any{
			specPhaseFixture("SNST", "screening", passTo("MRST", "history"), creditFailTo("failed_snst")),
			specPhaseFixture("MRST", "screening", graduateTo("healthy"), map[string]any{"node": map[string]any{"to_role": "failed_mrst", "on_return": "retest_phase"}}),
		},
		map[string]any{
			"failed_snst": map[string]any{"wait_seconds": snstWait},
			"failed_mrst": map[string]any{"wait_seconds": mrstWait},
		},
		map[string]any{
			"role_bindings":      roleBindings,
			"role_intake_policy": map[string]any{"failed_snst": "none", "failed_mrst": "none", "healthy": "none"},
		},
	)
}

// twoFailureRolesPhases and twoFailureRolesEdges are what every
// twoFailureRolesSpec draws before its handoffs
var (
	twoFailureRolesPhases = []touchlessPhaseNode{
		{ID: "SNST", Label: "SNST", Role: "screening", Binding: "screening_reservation", Order: 1},
		{ID: "MRST", Label: "MRST", Role: "screening", Binding: "screening_reservation", Order: 2},
	}
	twoFailureRolesEdges = []touchlessPhaseEdge{
		{ID: "SNST-MRST", FromPhaseID: "SNST", ToPhaseID: "MRST", Relationship: "HISTORY"},
	}
)

// The parser classes the roles; the page only lays out the resolved shape,
// drawing a role only where a phase or an edge reaches it. A box is a
// placement: destination roles one delivery would match draw as one box
func TestTouchlessTopology(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		spec map[string]any
		want touchlessTopology
	}{
		{
			// the holding role is in role_bindings and hold_policy but no edge
			// reaches it, so it draws no box, and the failed destination keeps
			// its wait
			name: "testing, graduation and awaited roles; holding role draws no box",
			spec: fourPhaseHoldingRoleSpec(),
			want: touchlessTopology{
				Phases: []touchlessPhaseNode{
					{ID: "SNST", Label: "SNST", Role: "screening", Binding: "screening_reservation", Order: 1},
					{ID: "MNST", Label: "MNST", Role: "screening", Binding: "screening_reservation", Order: 2},
					{ID: "MRST", Label: "MRST", Role: "multirack", Binding: "multirack_reservation", Order: 3},
					{ID: "WLST", Label: "WLST", Role: "multirack", Binding: "multirack_reservation", Order: 4},
				},
				Edges: []touchlessPhaseEdge{
					{ID: "SNST-MNST", FromPhaseID: "SNST", ToPhaseID: "MNST", Relationship: "HISTORY"},
					{ID: "MNST-MRST", FromPhaseID: "MNST", ToPhaseID: "MRST", Relationship: "MOVE"},
					{ID: "MRST-WLST", FromPhaseID: "MRST", ToPhaseID: "WLST", Relationship: "HISTORY"},
				},
				Handoffs: []touchlessHandoffNode{
					{ID: "screening", Label: "screening", Class: touchless.RoleClassTesting, Binding: "screening_reservation", SourcePhaseIDs: []string{}},
					{ID: "multirack", Label: "multirack", Class: touchless.RoleClassTesting, Binding: "multirack_reservation", SourcePhaseIDs: []string{}},
					{ID: "healthy", Label: "healthy", Class: touchless.RoleClassGraduationTarget, Binding: "healthy_reservation", SourcePhaseIDs: []string{"WLST"}},
					{ID: "failed", Label: "failed", Class: touchless.RoleClassAwaitedFailure, Binding: "failed_reservation", WaitSeconds: 10800, SourcePhaseIDs: []string{"SNST"}},
				},
			},
		},
		{
			name: "unhealthy failure role and release graduation",
			spec: twoPhaseNeverHoldReleaseSpec(),
			want: touchlessTopology{
				Phases: []touchlessPhaseNode{
					{ID: "SNST", Label: "SNST", Role: "screening", Binding: "screening_reservation", Order: 1},
					{ID: "MRST", Label: "MRST", Role: "screening", Binding: "screening_reservation", Order: 2},
				},
				Edges: []touchlessPhaseEdge{
					{ID: "SNST-MRST", FromPhaseID: "SNST", ToPhaseID: "MRST", Relationship: "HISTORY"},
				},
				Handoffs: []touchlessHandoffNode{
					{ID: "screening", Label: "screening", Class: touchless.RoleClassTesting, Binding: "screening_reservation", SourcePhaseIDs: []string{}},
					{ID: "healthy", Label: "healthy", Class: touchless.RoleClassGraduationTarget, Release: true, SourcePhaseIDs: []string{"MRST"}},
					{ID: "failed", Label: "failed", Class: touchless.RoleClassUnhealthyFailure, Binding: "failed_reservation", SourcePhaseIDs: []string{"SNST", "MRST"}},
				},
			},
		},
		{
			// a to_role naming the phase's own role finishes in place and mints
			// no graduation target
			name: "five phases finishing in place",
			spec: touchlessSpecFixture(
				[]any{
					specPhaseFixture("P1", "stage_a", passTo("P2", "history"), nil),
					specPhaseFixture("P2", "stage_a", passTo("P3", "move"), nil),
					specPhaseFixture("P3", "stage_b", passTo("P4", "history"), nil),
					specPhaseFixture("P4", "stage_b", passTo("P5", "move"), nil),
					specPhaseFixture("P5", "stage_c", graduateTo("stage_c"), nil),
				},
				nil,
				map[string]any{
					"role_bindings": map[string]any{"stage_a": "a_reservation", "stage_b": "b_reservation", "stage_c": "c_reservation"},
				},
			),
			want: touchlessTopology{
				Phases: []touchlessPhaseNode{
					{ID: "P1", Label: "P1", Role: "stage_a", Binding: "a_reservation", Order: 1},
					{ID: "P2", Label: "P2", Role: "stage_a", Binding: "a_reservation", Order: 2},
					{ID: "P3", Label: "P3", Role: "stage_b", Binding: "b_reservation", Order: 3},
					{ID: "P4", Label: "P4", Role: "stage_b", Binding: "b_reservation", Order: 4},
					{ID: "P5", Label: "P5", Role: "stage_c", Binding: "c_reservation", Order: 5},
				},
				Edges: []touchlessPhaseEdge{
					{ID: "P1-P2", FromPhaseID: "P1", ToPhaseID: "P2", Relationship: "HISTORY"},
					{ID: "P2-P3", FromPhaseID: "P2", ToPhaseID: "P3", Relationship: "MOVE"},
					{ID: "P3-P4", FromPhaseID: "P3", ToPhaseID: "P4", Relationship: "HISTORY"},
					{ID: "P4-P5", FromPhaseID: "P4", ToPhaseID: "P5", Relationship: "MOVE"},
				},
				Handoffs: []touchlessHandoffNode{
					{ID: "stage_a", Label: "stage_a", Class: touchless.RoleClassTesting, Binding: "a_reservation", SourcePhaseIDs: []string{}},
					{ID: "stage_b", Label: "stage_b", Class: touchless.RoleClassTesting, Binding: "b_reservation", SourcePhaseIDs: []string{}},
					{ID: "stage_c", Label: "stage_c", Class: touchless.RoleClassTesting, Binding: "c_reservation", SourcePhaseIDs: []string{}},
				},
			},
		},
		{
			name: "failure roles sharing a binding and delivery draw one box",
			spec: twoFailureRolesSpec(map[string]any{"failed_snst": "failed_reservation", "failed_mrst": "failed_reservation", "healthy": "healthy_reservation"}, 10800, 10800),
			want: touchlessTopology{
				Phases: twoFailureRolesPhases,
				Edges:  twoFailureRolesEdges,
				Handoffs: []touchlessHandoffNode{
					{ID: "screening", Label: "screening", Class: touchless.RoleClassTesting, Binding: "screening_reservation", SourcePhaseIDs: []string{}},
					{ID: "healthy", Label: "healthy", Class: touchless.RoleClassGraduationTarget, Binding: "healthy_reservation", SourcePhaseIDs: []string{"MRST"}},
					{ID: "failed_snst", Label: "failed_snst / failed_mrst", Class: touchless.RoleClassAwaitedFailure, Binding: "failed_reservation", WaitSeconds: 10800, SourcePhaseIDs: []string{"SNST", "MRST"}},
				},
			},
		},
		{
			name: "failure roles with different bindings draw a box each",
			spec: twoFailureRolesSpec(map[string]any{"failed_snst": "snst_reservation", "failed_mrst": "mrst_reservation", "healthy": "healthy_reservation"}, 10800, 10800),
			want: touchlessTopology{
				Phases: twoFailureRolesPhases,
				Edges:  twoFailureRolesEdges,
				Handoffs: []touchlessHandoffNode{
					{ID: "screening", Label: "screening", Class: touchless.RoleClassTesting, Binding: "screening_reservation", SourcePhaseIDs: []string{}},
					{ID: "healthy", Label: "healthy", Class: touchless.RoleClassGraduationTarget, Binding: "healthy_reservation", SourcePhaseIDs: []string{"MRST"}},
					{ID: "failed_snst", Label: "failed_snst", Class: touchless.RoleClassAwaitedFailure, Binding: "snst_reservation", WaitSeconds: 10800, SourcePhaseIDs: []string{"SNST"}},
					{ID: "failed_mrst", Label: "failed_mrst", Class: touchless.RoleClassAwaitedFailure, Binding: "mrst_reservation", WaitSeconds: 10800, SourcePhaseIDs: []string{"MRST"}},
				},
			},
		},
		{
			// graduation and failure deliveries record different transitions,
			// so no delivery matches both roles
			name: "a graduation role and a failure role sharing a binding draw a box each",
			spec: twoFailureRolesSpec(map[string]any{"failed_snst": "snst_reservation", "failed_mrst": "shared_reservation", "healthy": "shared_reservation"}, 10800, 10800),
			want: touchlessTopology{
				Phases: twoFailureRolesPhases,
				Edges:  twoFailureRolesEdges,
				Handoffs: []touchlessHandoffNode{
					{ID: "screening", Label: "screening", Class: touchless.RoleClassTesting, Binding: "screening_reservation", SourcePhaseIDs: []string{}},
					{ID: "healthy", Label: "healthy", Class: touchless.RoleClassGraduationTarget, Binding: "shared_reservation", SourcePhaseIDs: []string{"MRST"}},
					{ID: "failed_snst", Label: "failed_snst", Class: touchless.RoleClassAwaitedFailure, Binding: "snst_reservation", WaitSeconds: 10800, SourcePhaseIDs: []string{"SNST"}},
					{ID: "failed_mrst", Label: "failed_mrst", Class: touchless.RoleClassAwaitedFailure, Binding: "shared_reservation", WaitSeconds: 10800, SourcePhaseIDs: []string{"MRST"}},
				},
			},
		},
		{
			// any one wait would misstate the other role's
			name: "failure roles sharing a box with different waits show no wait",
			spec: twoFailureRolesSpec(map[string]any{"failed_snst": "failed_reservation", "failed_mrst": "failed_reservation", "healthy": "healthy_reservation"}, 10800, 3600),
			want: touchlessTopology{
				Phases: twoFailureRolesPhases,
				Edges:  twoFailureRolesEdges,
				Handoffs: []touchlessHandoffNode{
					{ID: "screening", Label: "screening", Class: touchless.RoleClassTesting, Binding: "screening_reservation", SourcePhaseIDs: []string{}},
					{ID: "healthy", Label: "healthy", Class: touchless.RoleClassGraduationTarget, Binding: "healthy_reservation", SourcePhaseIDs: []string{"MRST"}},
					{ID: "failed_snst", Label: "failed_snst / failed_mrst", Class: touchless.RoleClassAwaitedFailure, Binding: "failed_reservation", SourcePhaseIDs: []string{"SNST", "MRST"}},
				},
			},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			encoded, err := pipeline.EncodeSpec(tt.spec)
			if err != nil {
				t.Fatal(err)
			}
			shape, err := touchless.ResolveRegisteredSpec(encoded, touchless.PlatformSlurm)
			if err != nil {
				t.Fatalf("ResolveRegisteredSpec: %v", err)
			}
			got := touchlessTopologyOf(shape)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("view =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

// A box whose grouped roles wait differently shows no wait, and a role joining
// later with the first role's wait does not restore it
func TestTouchlessHandoffNodesMixedWaitStaysHidden(t *testing.T) {
	t.Parallel()
	shape := touchless.SpecShape{
		Phases: []touchless.SpecShapePhase{
			{Name: "SNST", Role: "screening", OnPassTo: "MRST", OnFail: map[string]string{"node": "failed_a"}},
			{Name: "MRST", Role: "screening", OnFail: map[string]string{"node": "failed_b", "rack": "failed_c"}},
		},
		Roles: []touchless.SpecShapeRole{
			{Name: "failed_a", Class: touchless.RoleClassAwaitedFailure, Binding: "failed_reservation", Wait: 3 * time.Hour},
			{Name: "failed_b", Class: touchless.RoleClassAwaitedFailure, Binding: "failed_reservation", Wait: time.Hour},
			{Name: "failed_c", Class: touchless.RoleClassAwaitedFailure, Binding: "failed_reservation", Wait: 3 * time.Hour},
			{Name: "screening", Class: touchless.RoleClassTesting, Binding: "screening_reservation"},
		},
	}
	want := []touchlessHandoffNode{
		{ID: "screening", Label: "screening", Class: touchless.RoleClassTesting, Binding: "screening_reservation", SourcePhaseIDs: []string{}},
		{ID: "failed_a", Label: "failed_a / failed_b / failed_c", Class: touchless.RoleClassAwaitedFailure, Binding: "failed_reservation", SourcePhaseIDs: []string{"SNST", "MRST"}},
	}
	if got := touchlessHandoffNodes(shape); !reflect.DeepEqual(got, want) {
		t.Fatalf("handoffs =\n%+v\nwant\n%+v", got, want)
	}
}

// Each handoff role is counted where its deliveries land: a bound role at its
// binding, a release role by the transition the engine records for its class.
// Every failure role's binding, holding roles included, keeps a routed node
// placed
func TestTouchlessHandoffReads(t *testing.T) {
	t.Parallel()
	scope := pipeline.TouchlessPipelineScope()
	shape := touchless.SpecShape{
		Phases: []touchless.SpecShapePhase{
			{Name: "SNST", Role: "screening", OnPassTo: "MRST", OnFail: map[string]string{"node": "failed"}},
			{Name: "MRST", Role: "screening", OnPassToRole: "released", OnFail: map[string]string{"node": "triage"}},
		},
		Roles: []touchless.SpecShapeRole{
			{Name: "failed", Class: touchless.RoleClassUnhealthyFailure, Binding: "failed_reservation"},
			{Name: "holding", Class: touchless.RoleClassAwaitedFailure, Binding: "holding_reservation"},
			{Name: "released", Class: touchless.RoleClassGraduationTarget, Release: true},
			{Name: "screening", Class: touchless.RoleClassTesting, Binding: "screening_reservation"},
			{Name: "triage", Class: touchless.RoleClassAwaitedFailure, Binding: "triage_reservation"},
		},
	}
	placement := pipeline.Placement{Predicate: pipeline.AlwaysPlaced}
	got := touchlessHandoffReads(scope, shape, placement)
	want := pipeline.GetHandoffStateInfoArgs{
		Scope:              scope,
		Bindings:           []string{"failed_reservation", "triage_reservation"},
		ReleaseTransitions: []pipeline.NodeTransitionType{pipeline.NodeTransitionMovedToHealthy},
		FailureBindings:    []string{"failed_reservation", "holding_reservation", "triage_reservation"},
		Placement:          placement,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %+v, want %+v", got, want)
	}
}

// A handoff row counts in every drawn box its delivery matches. Roles sharing a
// binding and a delivery share one box, so their nodes count once; release
// roles sharing a transition each show the same nodes
func TestTouchlessStateMetrics(t *testing.T) {
	t.Parallel()
	shape := touchless.SpecShape{
		Phases: []touchless.SpecShapePhase{
			{Name: "SNST", Role: "screening", OnPassTo: "MRST", OnFail: map[string]string{"node": "failed_snst"}},
			{Name: "MRST", Role: "screening", OnPassToRole: "healthy", OnFail: map[string]string{"node": "failed_mrst", "rack": "written_off"}},
		},
		Roles: []touchless.SpecShapeRole{
			{Name: "failed_mrst", Class: touchless.RoleClassAwaitedFailure, Binding: "shared_failed"},
			{Name: "failed_snst", Class: touchless.RoleClassAwaitedFailure, Binding: "shared_failed"},
			{Name: "healthy", Class: touchless.RoleClassGraduationTarget, Release: true},
			{Name: "screening", Class: touchless.RoleClassTesting, Binding: "screening"},
			{Name: "written_off", Class: touchless.RoleClassUnhealthyFailure, Binding: "shared_failed"},
		},
	}
	row := func(transition pipeline.NodeTransitionType, binding string, hostnames ...string) pipeline.HandoffStateInfo {
		return pipeline.HandoffStateInfo{TransitionType: transition, ToReservation: binding, Hostnames: hostnames, DatacenterNodeIDs: dcnIDs(hostnames)}
	}
	breakfix, unhealthy, healthy := pipeline.NodeTransitionRoutedToBreakfix, pipeline.NodeTransitionRoutedToUnhealthy, pipeline.NodeTransitionMovedToHealthy
	tests := []struct {
		name          string
		phaseInfo     []pipeline.PhaseActivityInfo
		handoffInfo   []pipeline.HandoffStateInfo
		live          []string
		wantPhases    []touchlessPhaseMetrics
		wantHandoffs  []touchlessHandoffMetrics
		wantUnmatched []pipeline.HandoffStateInfo
	}{
		{
			// written_off shares the binding but records another transition
			name: "failure roles sharing a binding and transition count the delivered nodes once",
			handoffInfo: []pipeline.HandoffStateInfo{
				row(breakfix, "shared_failed", "node-a", "node-b"),
				row(unhealthy, "shared_failed", "node-d"),
			},
			live:       []string{"node-a", "node-b", "node-d"},
			wantPhases: []touchlessPhaseMetrics{},
			wantHandoffs: []touchlessHandoffMetrics{
				{HandoffID: "failed_snst", Count: 2, NodeIds: []string{"node-a", "node-b"}},
				{HandoffID: "written_off", Count: 1, NodeIds: []string{"node-d"}},
			},
		},
		{
			name: "a delivery no drawn role matches counts nowhere",
			handoffInfo: []pipeline.HandoffStateInfo{
				// no drawn role binds the recorded binding
				row(breakfix, "other_failed", "node-a"),
				row(healthy, "", "node-b"),
			},
			live:       []string{"node-a", "node-b"},
			wantPhases: []touchlessPhaseMetrics{},
			wantHandoffs: []touchlessHandoffMetrics{
				{HandoffID: "healthy", Count: 1, NodeIds: []string{"node-b"}},
			},
			wantUnmatched: []pipeline.HandoffStateInfo{row(breakfix, "other_failed", "node-a")},
		},
		{
			name: "nodes gone from the inventory drop, leaving an empty box and no running average",
			phaseInfo: []pipeline.PhaseActivityInfo{{
				Phase: "SNST", AvgRunningSeconds: 30,
				ReadyHostnames: []string{"node-a"}, ReadyDatacenterNodeIDs: dcnIDs([]string{"node-a"}),
				RunningHostnames: []string{"node-gone"}, RunningDatacenterNodeIDs: dcnIDs([]string{"node-gone"}),
			}},
			handoffInfo: []pipeline.HandoffStateInfo{row(breakfix, "shared_failed", "node-gone")},
			live:        []string{"node-a"},
			wantPhases: []touchlessPhaseMetrics{{
				PhaseID: "SNST", ReadyNodeIds: []string{"node-a"}, RunningNodeIds: []string{},
				FailedNodeIds: []string{}, ErroredNodeIds: []string{}, SkippedNodeIds: []string{},
			}},
			wantHandoffs: []touchlessHandoffMetrics{
				{HandoffID: "failed_snst", Count: 0, NodeIds: []string{}},
			},
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			live := map[touchlessPipelineNodeRef]struct{}{}
			for _, hostname := range tt.live {
				live[touchlessPipelineNodeRef{hostname: hostname, datacenterNodeID: "dcn-" + hostname}] = struct{}{}
			}
			phases, handoffs, unmatched, err := touchlessStateMetrics(shape, tt.phaseInfo, tt.handoffInfo, live)
			if err != nil {
				t.Fatalf("touchlessStateMetrics: %v", err)
			}
			if !reflect.DeepEqual(phases, tt.wantPhases) {
				t.Errorf("phase metrics =\n%+v\nwant\n%+v", phases, tt.wantPhases)
			}
			if !reflect.DeepEqual(handoffs, tt.wantHandoffs) {
				t.Errorf("handoff metrics =\n%+v\nwant\n%+v", handoffs, tt.wantHandoffs)
			}
			if !reflect.DeepEqual(unmatched, tt.wantUnmatched) {
				t.Errorf("unmatched rows =\n%+v\nwant\n%+v", unmatched, tt.wantUnmatched)
			}
		})
	}
}

// dcnIDs is each hostname's datacenter node ID in the metrics fixtures
func dcnIDs(hostnames []string) []string {
	ids := make([]string, 0, len(hostnames))
	for _, hostname := range hostnames {
		ids = append(ids, "dcn-"+hostname)
	}
	return ids
}
