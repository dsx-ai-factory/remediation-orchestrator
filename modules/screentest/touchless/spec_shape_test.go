// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"reflect"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// A registered spec round-trips through JSON (numbers come back as floats) and
// resolves on its wired platform, block included, to the parser's own classes
func TestResolveRegisteredSpec(t *testing.T) {
	t.Parallel()
	phase := func(name, role string, onPass map[string]any) map[string]any {
		return map[string]any{
			"name": name, "role": role, "on_pass": onPass, "suite": name,
			"grouping": map[string]any{"unit": "node"}, "launch": map[string]any{"unit": "node"},
		}
	}
	snst := phase("snst", "screening", map[string]any{"to": "mrst", "via": "history"})
	snst["on_fail"] = map[string]any{"node": map[string]any{"to_role": "failed", "on_return": "credit"}}
	encoded, err := pipeline.EncodeSpec(map[string]any{
		"name": "e2e_touchless_pipeline",
		"suites": map[string]any{
			"snst": map[string]any{"script_name": "screen.star", "workflow_name": "snst"},
			"mrst": map[string]any{"script_name": "screen.star", "workflow_name": "mrst"},
		},
		"phases": []any{snst, phase("mrst", "screening", map[string]any{"to_role": "healthy"})},
		"hold_policy": map[string]any{
			"failed":  map[string]any{"wait_seconds": 10800},
			"holding": "never",
		},
		"bindings": map[string]any{
			"role_bindings":        map[string]any{"screening": "screentest", "failed": "screentest-failed", "holding": "screentest-holding"},
			"release_roles":        []any{"healthy"},
			"role_intake_policy":   map[string]any{"failed": "none", "holding": "none", "healthy": "none"},
			"notification_channel": "example-notifications",
			"slurm":                map[string]any{"transient_drain_reason_prefix": "[example]"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ResolveRegisteredSpec(encoded, PlatformSlurm)
	if err != nil {
		t.Fatalf("ResolveRegisteredSpec: %v", err)
	}
	want := SpecShape{
		Name: "e2e_touchless_pipeline",
		Phases: []SpecShapePhase{
			{Name: "SNST", Role: "screening", OnPassTo: "MRST", OnPassVia: "history", OnFail: map[string]string{"node": "failed"}},
			{Name: "MRST", Role: "screening", OnPassToRole: "healthy", OnFail: map[string]string{}},
		},
		Roles: []SpecShapeRole{
			{Name: "failed", Class: RoleClassAwaitedFailure, Wait: 3 * time.Hour, Binding: "screentest-failed"},
			{Name: "healthy", Class: RoleClassGraduationTarget, Release: true},
			{Name: "holding", Class: RoleClassUnhealthyFailure, Binding: "screentest-holding"},
			{Name: "screening", Class: RoleClassTesting, Binding: "screentest"},
		},
		Placement: pipeline.Placement{
			Predicate:     slurmReservationPlaced{},
			PhaseBindings: map[pipeline.PhaseType]string{"SNST": "screentest", "MRST": "screentest"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("shape =\n%+v\nwant\n%+v", got, want)
	}
}

// Phases come back in walk order from the parser's walk root, so a spec
// declaring a later phase first still starts where its nodes start
func TestResolveRegisteredSpecFollowsThePassChain(t *testing.T) {
	t.Parallel()
	phase := func(name string, onPass map[string]any) map[string]any {
		return map[string]any{
			"name": name, "role": "screening", "on_pass": onPass, "suite": name,
			"grouping": map[string]any{"unit": "node"}, "launch": map[string]any{"unit": "node"},
		}
	}
	encoded, err := pipeline.EncodeSpec(map[string]any{
		"name": "e2e_touchless_pipeline",
		"suites": map[string]any{
			"snst": map[string]any{"script_name": "screen.star", "workflow_name": "snst"},
			"mnst": map[string]any{"script_name": "screen.star", "workflow_name": "mnst"},
			"mrst": map[string]any{"script_name": "screen.star", "workflow_name": "mrst"},
		},
		"phases": []any{
			phase("mrst", map[string]any{"to_role": "screening"}),
			phase("snst", map[string]any{"to": "mnst", "via": "history"}),
			phase("mnst", map[string]any{"to": "mrst", "via": "history"}),
		},
		"bindings": map[string]any{
			"role_bindings":        map[string]any{"screening": "screentest"},
			"notification_channel": "example-notifications",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ResolveRegisteredSpec(encoded, PlatformSlurm)
	if err != nil {
		t.Fatalf("ResolveRegisteredSpec: %v", err)
	}
	order := make([]pipeline.PhaseType, 0, len(got.Phases))
	for _, phase := range got.Phases {
		order = append(order, phase.Name)
	}
	if !reflect.DeepEqual(order, []pipeline.PhaseType{"SNST", "MNST", "MRST"}) {
		t.Fatalf("phases %v, want walk order SNST, MNST, MRST", order)
	}
}

// Each platform states its own placement check: kubernetes checks the fence
// by the parser's own key, and nico, which only releases, checks nothing
func TestResolveRegisteredSpecStatesThePlatformsPlacement(t *testing.T) {
	t.Parallel()
	tests := []struct {
		platform string
		spec     map[string]any
		want     pipeline.Placement
	}{
		{
			platform: PlatformKubernetes,
			spec:     kubeSpecDict(),
			want: pipeline.Placement{
				Predicate:     kubernetesFencePlaced{fenceTaintKey: testKubeFenceKey},
				PhaseBindings: map[pipeline.PhaseType]string{"SNST": "screening", "MNST": "screening"},
			},
		},
		{platform: PlatformNico, spec: nicoSpecDict(), want: pipeline.Placement{Predicate: pipeline.AlwaysPlaced}},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.platform, func(t *testing.T) {
			t.Parallel()
			encoded, err := pipeline.EncodeSpec(tt.spec)
			if err != nil {
				t.Fatal(err)
			}
			got, err := ResolveRegisteredSpec(encoded, tt.platform)
			if err != nil {
				t.Fatalf("ResolveRegisteredSpec: %v", err)
			}
			if !reflect.DeepEqual(got.Placement, tt.want) {
				t.Fatalf("placement = %+v, want %+v", got.Placement, tt.want)
			}
		})
	}
}

// A platform's placement check refuses what it cannot check instead of reading
// every node as gone: slurm reads each phase's reservation, kubernetes its
// fence taint key
func TestPlatformPlacementChecksRefuseAMissingInput(t *testing.T) {
	t.Parallel()
	phaseBindings := map[pipeline.PhaseType]string{"SNST": "screentest"}
	if err := (slurmReservationPlaced{}).Validate(nil); err == nil {
		t.Error("slurm check accepted no phase bindings")
	}
	if err := (slurmReservationPlaced{}).Validate(phaseBindings); err != nil {
		t.Errorf("slurm check refused phase bindings: %v", err)
	}
	if err := (kubernetesFencePlaced{}).Validate(phaseBindings); err == nil {
		t.Error("kubernetes check accepted no fence taint key")
	}
	if err := (kubernetesFencePlaced{fenceTaintKey: testKubeFenceKey}).Validate(nil); err != nil {
		t.Errorf("kubernetes check refused a fence taint key without phase bindings: %v", err)
	}
}
