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
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/tern/v2/migrate"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/schema"
)

func TestCheckVersion(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset int32
	}{
		{name: "current"},
		{name: "behind", offset: -1},
		{name: "ahead", offset: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := dbtest.NewMaestroTestDB(t)
			var required int32
			if err := pool.QueryRow(t.Context(), "SELECT version FROM db_version").Scan(&required); err != nil {
				t.Fatal(err)
			}
			actual := required + tc.offset
			if _, err := pool.Exec(t.Context(), "UPDATE db_version SET version = @version", pgx.NamedArgs{"version": actual}); err != nil {
				t.Fatal(err)
			}

			err := schema.CheckVersion(t.Context(), pool.Config().ConnString())
			if tc.offset < 0 {
				want := fmt.Sprintf("database schema version %d is behind required version %d", actual, required)
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Fatalf("CheckVersion() = %v, want %q", err, want)
				}
			} else if err != nil {
				t.Fatalf("CheckVersion() = %v, want nil", err)
			}

			var after int32
			if err := pool.QueryRow(t.Context(), "SELECT version FROM db_version").Scan(&after); err != nil {
				t.Fatal(err)
			}
			if after != actual {
				t.Fatalf("CheckVersion changed schema version from %d to %d", actual, after)
			}
		})
	}
}

func TestCheckVersionMissingTable(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	if err := schema.CheckVersion(t.Context(), pool.Config().ConnString()); err == nil {
		t.Fatal("CheckVersion succeeded without a version table")
	}
	var exists bool
	if err := pool.QueryRow(t.Context(), "SELECT to_regclass('db_version') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("CheckVersion created the version table")
	}
}

func TestCheckVersionEmptyTable(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	if _, err := pool.Exec(t.Context(), "DELETE FROM db_version"); err != nil {
		t.Fatal(err)
	}
	if err := schema.CheckVersion(t.Context(), pool.Config().ConnString()); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("CheckVersion() = %v, want pgx.ErrNoRows", err)
	}
}

func TestMigrateSuppressesBadVersion(t *testing.T) {
	connString := dbtest.NewMaestroTestDBWithBadMigrationVersion(t, 1, 9999).Config().ConnString()

	if err := schema.Migrate(t.Context(), slogt.New(t), connString); err != nil {
		t.Fatalf("Migrate returned err %v, want nil", err)
	}
}

func TestMigrateToSuppressesBadVersion(t *testing.T) {
	connString := dbtest.NewMaestroTestDBWithBadMigrationVersion(t, 1, 9999).Config().ConnString()

	if err := schema.MigrateTo(t.Context(), slogt.New(t), connString, 1); err != nil {
		t.Fatalf("MigrateTo returned err %v, want nil", err)
	}
}

func TestMigrateStrictPropagatesBadVersion(t *testing.T) {
	connString := dbtest.NewMaestroTestDBWithBadMigrationVersion(t, 1, 9999).Config().ConnString()

	err := schema.MigrateStrict(t.Context(), slogt.New(t), connString)
	var badVersionErr migrate.BadVersionError
	if !errors.As(err, &badVersionErr) {
		t.Fatalf("got err %v, want wrapping migrate.BadVersionError", err)
	}
}

func TestMigrateStrictAppliesMigrations(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)

	if err := schema.MigrateStrict(t.Context(), slogt.New(t), pool.Config().ConnString()); err != nil {
		t.Fatalf("MigrateStrict failed: %v", err)
	}

	dbtest.AssertDBVersionMatchesFullyMigrated(t, pool)
}
