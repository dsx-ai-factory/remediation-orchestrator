// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package schema_test

import (
	"errors"
	"strconv"
	"testing"

	"github.com/jackc/tern/v2/migrate"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestSchemaHistoryCheckpoints(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	if _, err := pool.Exec(t.Context(), `
		CREATE TABLE history_checkpoint_sentinels (value text NOT NULL);
		INSERT INTO history_checkpoint_sentinels VALUES ('preserved')
	`); err != nil {
		t.Fatalf("create checkpoint sentinel: %v", err)
	}
	assertSentinel := func(t *testing.T) {
		t.Helper()
		var count int
		var value string
		if err := pool.QueryRow(t.Context(), `
			SELECT count(*), min(value) FROM history_checkpoint_sentinels
		`).Scan(&count, &value); err != nil {
			t.Fatalf("read checkpoint sentinel: %v", err)
		}
		if count != 1 || value != "preserved" {
			t.Fatalf("checkpoint sentinel = (%d, %q), want (1, preserved)", count, value)
		}
	}

	for _, version := range []int32{55, 60, 104, 113, 219, 246, 251} {
		t.Run(strconv.Itoa(int(version)), func(t *testing.T) {
			schematest.MigrateTo(t, pool, version-1)
			assertMigrationVersion(t, pool, version-1)
			schematest.MigrateTo(t, pool, version)
			assertMigrationVersion(t, pool, version)
			assertSentinel(t)

			err := schema.MigrateTo(t.Context(), slogt.New(t), pool.Config().ConnString(), version-1)
			if version == 251 {
				var irreversible migrate.IrreversibleMigrationError
				if !errors.As(err, &irreversible) {
					t.Fatalf("checkpoint 251 down returned %v, want migrate.IrreversibleMigrationError", err)
				}
				assertMigrationVersion(t, pool, version)
			} else {
				if err != nil {
					t.Fatalf("checkpoint %d down: %v", version, err)
				}
				assertMigrationVersion(t, pool, version-1)
			}
			assertSentinel(t)
		})
	}
}

func TestSchemaHistoryFreshAndRerun(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	if err := schema.MigrateStrict(t.Context(), slogt.New(t), pool.Config().ConnString()); err != nil {
		t.Fatalf("migrate fresh database: %v", err)
	}
	dbtest.AssertDBVersionMatchesFullyMigrated(t, pool)
	var version int32
	if err := pool.QueryRow(t.Context(), "SELECT version FROM db_version").Scan(&version); err != nil {
		t.Fatalf("read fresh database version: %v", err)
	}
	if _, err := pool.Exec(t.Context(), `
		CREATE TABLE history_rerun_sentinels (value text NOT NULL);
		INSERT INTO history_rerun_sentinels VALUES ('preserved')
	`); err != nil {
		t.Fatalf("create rerun sentinel: %v", err)
	}
	if err := schema.MigrateStrict(t.Context(), slogt.New(t), pool.Config().ConnString()); err != nil {
		t.Fatalf("rerun migrations: %v", err)
	}
	assertMigrationVersion(t, pool, version)
	var count int
	var value string
	if err := pool.QueryRow(t.Context(), `
		SELECT count(*), min(value) FROM history_rerun_sentinels
	`).Scan(&count, &value); err != nil {
		t.Fatalf("read rerun sentinel: %v", err)
	}
	if count != 1 || value != "preserved" {
		t.Fatalf("rerun sentinel = (%d, %q), want (1, preserved)", count, value)
	}
}
