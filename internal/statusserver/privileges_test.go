// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package statusserver

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

// leastPrivilegePool connects as a role holding only the DML grants the
// checks require: SELECT+UPDATE on tenants (FOR UPDATE needs both) and
// INSERT on the locked tables (LOCK ... ROW EXCLUSIVE requires any of
// INSERT/UPDATE/DELETE/TRUNCATE). Guards against a future least-privilege
// role migration silently breaking -- or a superuser test silently
// masking -- the endpoint's real production behavior.
// role names are per-test: roles are cluster-wide while test databases are
// not, so a shared name could collide or hold cross-database grants that
// block cleanup.
func leastPrivilegePool(t *testing.T, adminPool *pgxpool.Pool, role string) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	for _, stmt := range []string{
		`CREATE ROLE ` + role + ` LOGIN PASSWORD '` + role + `'`,
		`GRANT SELECT, UPDATE ON public.tenants TO ` + role,
		`GRANT INSERT ON public.knowledgegraph_facts TO ` + role,
		`GRANT INSERT ON public.script_workflow_events TO ` + role,
	} {
		if _, err := adminPool.Exec(ctx, stmt); err != nil {
			t.Fatalf("setup %q: %v", stmt, err)
		}
	}

	cfg, err := pgxpool.ParseConfig(adminPool.Config().ConnString())
	if err != nil {
		t.Fatalf("parse conn string: %v", err)
	}
	cfg.ConnConfig.User = role
	cfg.ConnConfig.Password = role
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect as least-privilege role: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestStatusChecksPassUnderLeastPrivilegeRole(t *testing.T) {
	adminPool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, adminPool)
	s := newTestServer(t, leastPrivilegePool(t, adminPool, "status_probe_min_pass"), &fakeTemporal{}, testConfig())

	code, res := getStatus(t, s)
	if code != http.StatusOK {
		t.Fatalf("expected 200 under least-privilege role, got %d: %+v", code, res)
	}
}

func TestStatusChecksFailLoudWhenWritePrivilegeRevoked(t *testing.T) {
	ctx := context.Background()
	adminPool := dbtest.NewMaestroTestDB(t)
	seedDefaultTenant(t, adminPool)
	restrictedPool := leastPrivilegePool(t, adminPool, "status_probe_min_revoke")

	if _, err := adminPool.Exec(ctx, `REVOKE INSERT ON public.knowledgegraph_facts FROM status_probe_min_revoke`); err != nil {
		t.Fatalf("revoke: %v", err)
	}

	s := newTestServer(t, restrictedPool, &fakeTemporal{}, testConfig())
	code, res := getStatus(t, s)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("expected loud 503 after privilege revocation, got %d: %+v", code, res)
	}
	if res.Checks["db_knowledgegraph"] != "failed" {
		t.Fatalf("expected db_knowledgegraph failed, got %+v", res)
	}
}
