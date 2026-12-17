// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/touchless"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// touchlessPlacementCase seeds a platform's sync tables for one tenant; placedAt
// maps each hostname to the binding the pipeline put it at
type touchlessPlacementCase struct {
	name   string
	seed   func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantUUID uuid.UUID, placedAt map[string]string)
	placed bool
}

// Each platform's placement check runs against its sync's own tables through
// both reads the page makes: a phase's node is ready while placed and missing
// otherwise, and a handoff's node counts while placed and drops otherwise.
// The pipeline package pins the reads' own logic with a stub check; this pins
// what each platform's check accepts as placed
func TestTouchlessPlacementChecksTheSyncTables(t *testing.T) {
	t.Parallel()
	pool := dbtest.NewMaestroTestDB(t)
	withinWindow := func(bindings map[string]string, start, end time.Time) map[string][2]time.Time {
		windows := map[string][2]time.Time{}
		for _, binding := range bindings {
			windows[binding] = [2]time.Time{start, end}
		}
		return windows
	}
	otherTenantCtx := func(t *testing.T) (context.Context, uuid.UUID) {
		other := uuid.New()
		return tenantcontext.WithTenantUUIDInContext(t.Context(), other.String()), other
	}
	slurmCases := []touchlessPlacementCase{
		{
			name: "a member of its binding's open reservation", placed: true,
			seed: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, _ uuid.UUID, placedAt map[string]string) {
				now := time.Now()
				setTouchlessSlurmReservations(t, ctx, pool, placedAt, withinWindow(placedAt, now.Add(-time.Hour), now.Add(time.Hour)))
			},
		},
		{
			name: "a member of another reservation",
			seed: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, _ uuid.UUID, placedAt map[string]string) {
				now := time.Now()
				elsewhere := map[string]string{}
				for hostname := range placedAt {
					elsewhere[hostname] = "other_reservation"
				}
				setTouchlessSlurmReservations(t, ctx, pool, elsewhere, withinWindow(elsewhere, now.Add(-time.Hour), now.Add(time.Hour)))
			},
		},
		{
			name: "a member of its binding's reservation after the window closed",
			seed: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, _ uuid.UUID, placedAt map[string]string) {
				now := time.Now()
				setTouchlessSlurmReservations(t, ctx, pool, placedAt, withinWindow(placedAt, now.Add(-48*time.Hour), now.Add(-24*time.Hour)))
			},
		},
		{
			name: "a member only under another tenant",
			seed: func(t *testing.T, _ context.Context, pool *pgxpool.Pool, _ uuid.UUID, placedAt map[string]string) {
				now := time.Now()
				otherCtx, _ := otherTenantCtx(t)
				setTouchlessSlurmReservations(t, otherCtx, pool, placedAt, withinWindow(placedAt, now.Add(-time.Hour), now.Add(time.Hour)))
			},
		},
	}
	kubernetesCases := []touchlessPlacementCase{
		{
			name: "fenced", placed: true,
			seed: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantUUID uuid.UUID, placedAt map[string]string) {
				for hostname := range placedAt {
					fenceTouchlessNodeForUITest(t, ctx, pool, tenantUUID, hostname, touchlessTestFenceKey)
				}
			},
		},
		{
			name: "tainted by another key",
			seed: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantUUID uuid.UUID, placedAt map[string]string) {
				for hostname := range placedAt {
					fenceTouchlessNodeForUITest(t, ctx, pool, tenantUUID, hostname, "example.com/other")
				}
			},
		},
		{
			name: "present with the fence lifted",
			seed: func(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantUUID uuid.UUID, placedAt map[string]string) {
				for hostname := range placedAt {
					fenceTouchlessNodeForUITest(t, ctx, pool, tenantUUID, hostname)
				}
			},
		},
		{
			name: "fenced only under another tenant",
			seed: func(t *testing.T, _ context.Context, pool *pgxpool.Pool, _ uuid.UUID, placedAt map[string]string) {
				otherCtx, other := otherTenantCtx(t)
				for hostname := range placedAt {
					fenceTouchlessNodeForUITest(t, otherCtx, pool, other, hostname, touchlessTestFenceKey)
				}
			},
		},
	}
	kubernetesSpec := twoPhaseNeverHoldReleaseSpec()
	kubernetesSpec["bindings"].(map[string]any)["kubernetes"] = map[string]any{"fence_taint_key": touchlessTestFenceKey}
	for _, platform := range []struct {
		name  string
		spec  map[string]any
		cases []touchlessPlacementCase
	}{
		{touchless.PlatformSlurm, twoPhaseNeverHoldReleaseSpec(), slurmCases},
		{touchless.PlatformKubernetes, kubernetesSpec, kubernetesCases},
	} {
		encoded, err := pipeline.EncodeSpec(platform.spec)
		if err != nil {
			t.Fatal(err)
		}
		shape, err := touchless.ResolveRegisteredSpec(encoded, platform.name)
		if err != nil {
			t.Fatalf("%s: ResolveRegisteredSpec: %v", platform.name, err)
		}
		for _, tt := range platform.cases {
			tt := tt
			t.Run(platform.name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()
				tenantUUID := uuid.New()
				ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
				run := createTouchlessPipelineRunForUITest(t, ctx, pool, tenantUUID)
				failed := "failed_reservation"
				// node_state is keyed by node ID alone, so each case's nodes are its own
				ready, routed := "dcn-ready-"+tenantUUID.String(), "dcn-routed-"+tenantUUID.String()
				applyTouchlessTransitionForUITest(t, ctx, pool, run.ID, ready, pipeline.NodeTransitionMovedToNextPhaseReservation, pipeline.PhaseSNST, pipeline.PhaseStatusDiscovered, pipeline.PhaseSNST)
				applyTouchlessHandoffForUITest(t, ctx, pool, run.ID, routed, pipeline.NodeTransitionRoutedToUnhealthy, pipeline.PhaseSNST, &failed)
				tt.seed(t, ctx, pool, tenantUUID, map[string]string{ready + "-host": "screening_reservation", routed + "-host": failed})

				scope := pipeline.TouchlessPipelineScope()
				phaseInfo, err := pipeline.GetPhaseActivityInfo(ctx, pool, scope, shape.Placement)
				if err != nil {
					t.Fatalf("GetPhaseActivityInfo: %v", err)
				}
				handoffInfo, err := pipeline.GetHandoffStateInfo(ctx, pool, touchlessHandoffReads(scope, shape, shape.Placement))
				if err != nil {
					t.Fatalf("GetHandoffStateInfo: %v", err)
				}
				wantPhase := pipeline.PhaseActivityInfo{Phase: pipeline.PhaseSNST, ReadyHostnames: []string{ready + "-host"}}
				var wantHandoff []string
				if tt.placed {
					wantHandoff = []string{routed + "-host"}
				} else {
					wantPhase = pipeline.PhaseActivityInfo{Phase: pipeline.PhaseSNST, MissingHostnames: []string{ready + "-host"}}
				}
				if len(phaseInfo) != 1 || phaseInfo[0].Phase != wantPhase.Phase ||
					!reflect.DeepEqual(phaseInfo[0].ReadyHostnames, nonNil(wantPhase.ReadyHostnames)) ||
					!reflect.DeepEqual(phaseInfo[0].MissingHostnames, nonNil(wantPhase.MissingHostnames)) {
					t.Errorf("phase info = %+v, want ready %v and missing %v", phaseInfo, wantPhase.ReadyHostnames, wantPhase.MissingHostnames)
				}
				var gotHandoff []string
				for _, info := range handoffInfo {
					if info.TransitionType == pipeline.NodeTransitionRoutedToUnhealthy && info.ToReservation == failed {
						gotHandoff = info.Hostnames
					}
				}
				if !reflect.DeepEqual(gotHandoff, wantHandoff) {
					t.Errorf("failed handoff hostnames = %v, want %v", gotHandoff, wantHandoff)
				}
			})
		}
	}
}

// nonNil is the read's answer for an empty bucket, which aggregates to an
// empty array rather than NULL
func nonNil(hostnames []string) []string {
	if hostnames == nil {
		return []string{}
	}
	return hostnames
}
