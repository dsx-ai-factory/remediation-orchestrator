// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

// roleCacheEvents is a two-frame run whose only classifiable target is function,
// so the observed call path is always "alpha_entry -> <function>".
func roleCacheEvents(function string) []WorkflowEvent {
	return []WorkflowEvent{
		characterizationEvent(1, EventFunctionCall, "alpha_entry", nil, `{}`),
		characterizationEvent(2, EventFunctionCall, function, nil, `{}`),
		characterizationEvent(3, EventFunctionReturn, function, intp(2), `{}`),
		characterizationEvent(4, EventFunctionReturn, "alpha_entry", intp(1), `{}`),
	}
}

func TestCharacterizeRoleCacheSemantics(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDB(t)

	t.Run("a trusted row is served and never rewritten", func(t *testing.T) {
		const function = "beta_check"
		identity := newRoleIdentity(function, "", "alpha_entry -> "+function)
		insertRoleCacheRow(t, ctx, pool, identity, RoleDiagnosis, defaultRoleCacheMinHits)

		calls := 0
		classifier := newTestClassifier(func(context.Context, llm.ChatArgs) (*llm.ChatResult, error) {
			calls++
			return &llm.ChatResult{Response: `{"calls":[{"seq":2,"role":"FIX"}]}`}, nil
		})
		graph, err := newBuilder(newStore(pool), classifier).buildFromEventsWithRoleCache(ctx, roleCacheEvents(function), nil, true)
		if err != nil {
			t.Fatalf("buildFromEventsWithRoleCache returned error: %v", err)
		}

		if calls != 0 {
			t.Errorf("model was called %d times for a trusted identity, want 0", calls)
		}
		node := graphNodeBySeq(t, graph, 2)
		if node.Role != RoleDiagnosis || node.ClassifiedBy != "cache" {
			t.Errorf("node = role %s classified_by %s, want the cached DIAGNOSIS", node.Role, node.ClassifiedBy)
		}

		// cacheClassifications skips every non-llm node, so the trusted row keeps
		// both its pre-existing role and its hit count.
		role, hits, found := roleCacheRow(t, ctx, pool, identity)
		if !found || role != RoleDiagnosis || hits != defaultRoleCacheMinHits {
			t.Errorf("row = role %s hits %d found %v, want DIAGNOSIS at %d hits", role, hits, found, defaultRoleCacheMinHits)
		}
		if _, _, found := roleCacheRow(t, ctx, pool, newRoleIdentity("alpha_entry", "", "alpha_entry")); found {
			t.Error("the deterministic trigger was written to the role cache")
		}
	})

	t.Run("a below-threshold row is rewritten and resets when the role changes", func(t *testing.T) {
		const function = "gamma_repair"
		identity := newRoleIdentity(function, "", "alpha_entry -> "+function)
		insertRoleCacheRow(t, ctx, pool, identity, RoleDiagnosis, defaultRoleCacheMinHits-1)

		calls := 0
		classifier := newTestClassifier(func(context.Context, llm.ChatArgs) (*llm.ChatResult, error) {
			calls++
			return &llm.ChatResult{Response: `{"calls":[{"seq":2,"role":"FIX"}]}`}, nil
		})
		graph, err := newBuilder(newStore(pool), classifier).buildFromEventsWithRoleCache(ctx, roleCacheEvents(function), nil, true)
		if err != nil {
			t.Fatalf("buildFromEventsWithRoleCache returned error: %v", err)
		}

		if calls != 1 {
			t.Errorf("model was called %d times for an untrusted identity, want 1", calls)
		}
		node := graphNodeBySeq(t, graph, 2)
		if node.Role != RoleFix || node.ClassifiedBy != "llm" {
			t.Errorf("node = role %s classified_by %s, want a fresh FIX from the model", node.Role, node.ClassifiedBy)
		}
		role, hits, found := roleCacheRow(t, ctx, pool, identity)
		if !found || role != RoleFix || hits != 1 {
			t.Errorf("row = role %s hits %d found %v, want FIX reset to 1 hit", role, hits, found)
		}
	})

	t.Run("an agreeing rewrite increments the hit count", func(t *testing.T) {
		const function = "delta_verify"
		identity := newRoleIdentity(function, "", "alpha_entry -> "+function)
		insertRoleCacheRow(t, ctx, pool, identity, RoleValidation, 1)

		classifier := newTestClassifier(func(context.Context, llm.ChatArgs) (*llm.ChatResult, error) {
			return &llm.ChatResult{Response: `{"calls":[{"seq":2,"role":"VALIDATION"}]}`}, nil
		})
		if _, err := newBuilder(newStore(pool), classifier).buildFromEventsWithRoleCache(ctx, roleCacheEvents(function), nil, true); err != nil {
			t.Fatalf("buildFromEventsWithRoleCache returned error: %v", err)
		}

		role, hits, found := roleCacheRow(t, ctx, pool, identity)
		if !found || role != RoleValidation || hits != 2 {
			t.Errorf("row = role %s hits %d found %v, want VALIDATION at 2 hits", role, hits, found)
		}
	})

	t.Run("a repruned subtree orphans its row and reclassifies as a miss", func(t *testing.T) {
		const function = "epsilon_probe"
		// The row was learned while an intervening frame was still a target, so
		// its call path no longer occurs once the subtree is pruned differently.
		orphaned := newRoleIdentity(function, "", "alpha_entry -> kappa_wrapper -> "+function)
		insertRoleCacheRow(t, ctx, pool, orphaned, RoleValidation, defaultRoleCacheMinHits)
		current := newRoleIdentity(function, "", "alpha_entry -> "+function)

		calls := 0
		classifier := newTestClassifier(func(context.Context, llm.ChatArgs) (*llm.ChatResult, error) {
			calls++
			return &llm.ChatResult{Response: `{"calls":[{"seq":2,"role":"ACTION"}]}`}, nil
		})
		graph, err := newBuilder(newStore(pool), classifier).buildFromEventsWithRoleCache(ctx, roleCacheEvents(function), nil, true)
		if err != nil {
			t.Fatalf("buildFromEventsWithRoleCache returned error: %v", err)
		}

		if calls != 1 {
			t.Errorf("model was called %d times for an orphaned identity, want 1", calls)
		}
		node := graphNodeBySeq(t, graph, 2)
		if node.Role != RoleAction || node.ClassifiedBy != "llm" {
			t.Errorf("node = role %s classified_by %s, want a fresh ACTION from the model", node.Role, node.ClassifiedBy)
		}
		role, hits, found := roleCacheRow(t, ctx, pool, orphaned)
		if !found || role != RoleValidation || hits != defaultRoleCacheMinHits {
			t.Errorf("orphaned row = role %s hits %d found %v, want it left untouched", role, hits, found)
		}
		role, hits, found = roleCacheRow(t, ctx, pool, current)
		if !found || role != RoleAction || hits != 1 {
			t.Errorf("row for the current call path = role %s hits %d found %v, want a new ACTION row at 1 hit", role, hits, found)
		}
	})
}

func graphNodeBySeq(t *testing.T, graph CausalGraph, seq int) CausalGraphNode {
	t.Helper()
	for _, node := range graph.Nodes {
		if node.SeqID == seq {
			return node
		}
	}
	t.Fatalf("graph has no node with seq %d: %+v", seq, graph.Nodes)
	return CausalGraphNode{}
}

func insertRoleCacheRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, identity roleIdentity, role string, hitCount int) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		INSERT INTO function_role_cache (tenant_uuid, function_name, subcommand, call_path, role, hit_count)
		VALUES (@tenant_uuid, @function_name, @subcommand, @call_path, @role, @hit_count)
	`, pgx.NamedArgs{
		"tenant_uuid":   tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"function_name": identity.FunctionName,
		"subcommand":    identity.Subcommand,
		"call_path":     identity.CallPath,
		"role":          role,
		"hit_count":     hitCount,
	}); err != nil {
		t.Fatalf("insert function role cache row: %v", err)
	}
}

func roleCacheRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, identity roleIdentity) (string, int, bool) {
	t.Helper()
	var role string
	var hitCount int
	err := pool.QueryRow(ctx, `
		SELECT role, hit_count
		FROM function_role_cache
		WHERE tenant_uuid = @tenant_uuid
		  AND function_name = @function_name
		  AND subcommand = @subcommand
		  AND call_path = @call_path
	`, pgx.NamedArgs{
		"tenant_uuid":   tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"function_name": identity.FunctionName,
		"subcommand":    identity.Subcommand,
		"call_path":     identity.CallPath,
	}).Scan(&role, &hitCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, false
	}
	if err != nil {
		t.Fatalf("query function role cache row: %v", err)
	}
	return role, hitCount, true
}
