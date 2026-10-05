// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package schema

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/tern/v2/migrate"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

//go:embed *.sql
var migrationFiles embed.FS

var (
	migrationBadVersionCounter metric.Int64Counter
	metricsOnce                sync.Once
)

type badVersionBehavior int

const (
	suppressBadVersion badVersionBehavior = iota
	propagateBadVersion
)

func initMetrics() {
	metricsOnce.Do(func() {
		mp := otel.GetMeterProvider()
		meter := mp.Meter(
			"maestro-schema-metrics",
			metric.WithInstrumentationVersion("1.0.0"),
		)

		migrationBadVersionCounter, _ = meter.Int64Counter(
			"maestro_migration_bad_version_error_total",
			metric.WithDescription("Count of migration failures due to bad version errors (typically from working on multiple branches)."),
		)
	})
}

func Migrate(ctx context.Context, l *slog.Logger, connString string) (err error) {
	return migrateWithTarget(ctx, l, connString, nil, suppressBadVersion)
}

func MigrateStrict(ctx context.Context, l *slog.Logger, connString string) (err error) {
	return migrateWithTarget(ctx, l, connString, nil, propagateBadVersion)
}

// CheckVersion verifies that externally managed migrations have reached the
// version required by this binary, without applying any migrations.
func CheckVersion(ctx context.Context, connString string) (err error) {
	files, err := migrate.FindMigrations(migrationFiles)
	if err != nil {
		return fmt.Errorf("failed to find schema migrations: %w", err)
	}
	required := int32(len(files))

	conn, err := pgx.Connect(ctx, connString)
	if err != nil {
		return fmt.Errorf("failed to connect to check database schema version: %w", err)
	}
	defer func() {
		if closeErr := conn.Close(ctx); closeErr != nil && err == nil {
			err = fmt.Errorf("failed to close schema check connection: %w", closeErr)
		}
	}()

	rows, err := conn.Query(ctx, "SELECT version FROM db_version")
	if err != nil {
		return fmt.Errorf("failed to read database schema version: %w", err)
	}
	version, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int32])
	if err != nil {
		return fmt.Errorf("failed to read database schema version: %w", err)
	}
	// Allow newer schemas for rollbacks, just as startup migrations do.
	if version < required {
		return fmt.Errorf("database schema version %d is behind required version %d; run maestro migrate before starting Maestro", version, required)
	}
	return nil
}

func MigrateTo(ctx context.Context, l *slog.Logger, connString string, targetVersion int32) (err error) {
	return migrateWithTarget(ctx, l, connString, &targetVersion, suppressBadVersion)
}

func migrateWithTarget(ctx context.Context, l *slog.Logger, connString string, targetVersion *int32, behavior badVersionBehavior) (err error) {
	initMetrics()

	pgxConn, err := pgx.Connect(ctx, connString)
	if err != nil {
		return fmt.Errorf("failed to create pgx connection used for migrations: %w", err)
	}
	defer func() {
		if closeErr := pgxConn.Close(ctx); closeErr != nil {
			err = fmt.Errorf("failed to close pgx connection used for migrations: %w", closeErr)
		}
	}()

	migrator, err := newMigrator(ctx, l, pgxConn)
	if err != nil {
		return err
	}

	if targetVersion != nil {
		err = migrator.MigrateTo(ctx, *targetVersion)
	} else {
		err = migrator.Migrate(ctx)
	}
	if err != nil {
		return handleMigrationError(ctx, l, err, behavior)
	}
	l.Debug("successfully applied migrations")

	return nil
}

func newMigrator(ctx context.Context, l *slog.Logger, pgxConn *pgx.Conn) (*migrate.Migrator, error) {
	migrator, err := migrate.NewMigrator(ctx, pgxConn, "db_version")
	if err != nil {
		return nil, fmt.Errorf("failed to create tern migrator: %w", err)
	}

	err = migrator.LoadMigrations(migrationFiles)
	if err != nil {
		return nil, fmt.Errorf("failed to load migrations into tern migrator: %w", err)
	}

	migrator.OnStart = func(sequence int32, name, direction, sql string) {
		l.Debug("applying migration", "sequence", sequence, "name", name, "direction", direction, "sql", sql)
	}

	return migrator, nil
}

func handleMigrationError(ctx context.Context, l *slog.Logger, err error, behavior badVersionBehavior) error {
	var badVersionErr migrate.BadVersionError
	if errors.As(err, &badVersionErr) {
		// blast radius on this should be very small for this error type and this can cause errors when rolling back in prod or working on multiple branches locally
		// @see https://github.com/jackc/tern/blob/v2.2.1/migrate/migrate.go#L298-L306
		l.Error("failed to migrate DB due to a bad version", "error", err)
		if migrationBadVersionCounter != nil {
			migrationBadVersionCounter.Add(ctx, 1)
		}
		if behavior == suppressBadVersion {
			return nil
		}
	}
	return fmt.Errorf("failed to migrate DB: %w", err)
}
