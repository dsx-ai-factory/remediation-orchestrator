// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package pgxstore

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

// ReadBundleSnapshot reads one stable tenant generation and active script view.
func (p *PGXStore) ReadBundleSnapshot(
	ctx context.Context,
	tenantUUID uuid.UUID,
) (scriptbundle.Snapshot, error) {
	tx, err := p.p.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return scriptbundle.Snapshot{}, fmt.Errorf("begin read-only plan transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var snapshot scriptbundle.Snapshot
	// Build the plan from one generation and runtime config.
	err = tx.QueryRow(ctx, `
		SELECT tenant.script_generation,
		       config.id,
		       config.config_toml
		FROM tenants tenant
		LEFT JOIN tenant_configs config
		  ON config.tenant_uuid = tenant.uuid
		 AND config.id = tenant.active_config_id
		WHERE tenant.uuid = @tenant_uuid
		  AND tenant.deleted_at IS NULL`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&snapshot.Generation, &snapshot.ConfigID, &snapshot.ConfigTOML)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return scriptbundle.Snapshot{}, tenantstore.ErrTenantNotFound
		}
		return scriptbundle.Snapshot{}, fmt.Errorf("read tenant bundle generation: %w", err)
	}

	// Bound legacy contents before decoding them, without duplicating source
	// bytes for every dependency edge in the later query.
	rows, err := tx.Query(ctx, `
		SELECT visible.name,
		       visible.contents_sha256,
		       CASE WHEN octet_length(visible.contents) <= @max_script_bytes THEN visible.contents END,
		       EXISTS (
		         SELECT 1
		         FROM script_versions_config traffic
		         WHERE traffic.tenant_uuid = visible.tenant_uuid
		           AND traffic.script_name = visible.name
		       )
		FROM tenant_visible_scripts visible
		WHERE visible.tenant_uuid = @tenant_uuid
		ORDER BY visible.name
		LIMIT @max_rows`,
		pgx.NamedArgs{
			"tenant_uuid":      tenantUUID,
			"max_script_bytes": scriptbundle.MaxScriptBytes,
			"max_rows":         scriptbundle.MaxScriptCount + 1,
		},
	)
	if err != nil {
		return scriptbundle.Snapshot{}, fmt.Errorf("query active tenant scripts: %w", err)
	}
	scriptCount, totalBytes := 0, 0
	snapshot.Scripts, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (scriptbundle.CurrentScript, error) {
		script := scriptbundle.CurrentScript{Dependencies: map[string]string{}}
		var content *string
		if scanErr := row.Scan(
			&script.Name,
			&script.ContentsSHA256,
			&content,
			&script.HasTrafficPolicy,
		); scanErr != nil {
			return scriptbundle.CurrentScript{}, fmt.Errorf("scan active tenant script: %w", scanErr)
		}
		if content == nil || scriptCount >= scriptbundle.MaxScriptCount {
			return scriptbundle.CurrentScript{}, fmt.Errorf("%w: current scripts exceed bundle limits", scriptbundlerelease.ErrInvalidBundle)
		}
		totalBytes += len(*content)
		if totalBytes > scriptbundle.MaxBundleScriptBytes {
			return scriptbundle.CurrentScript{}, fmt.Errorf("%w: current scripts exceed bundle limits", scriptbundlerelease.ErrInvalidBundle)
		}
		scriptCount++
		script.Content = *content
		return script, nil
	})
	if err != nil {
		return scriptbundle.Snapshot{}, fmt.Errorf("read active tenant scripts: %w", err)
	}
	byName := make(map[string]int, len(snapshot.Scripts))
	for i, script := range snapshot.Scripts {
		byName[script.Name] = i
	}
	rows, err = tx.Query(ctx, `
		SELECT visible.name, dependency.dependency_script_name,
		       COALESCE(pinned_dependency.contents_sha256, active_dependency.contents_sha256) AS dependency_hash
		FROM tenant_visible_scripts visible
		JOIN script_dependencies dependency ON dependency.dependent_script_id = visible.id
		LEFT JOIN scripts pinned_dependency
		  ON pinned_dependency.id = dependency.dependency_script_id
		 AND pinned_dependency.tenant_uuid = visible.tenant_uuid
		LEFT JOIN tenant_visible_scripts active_dependency
		  ON dependency.dependency_script_id IS NULL
		 AND active_dependency.tenant_uuid = visible.tenant_uuid
		 AND active_dependency.name = dependency.dependency_script_name
		WHERE visible.tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	)
	if err != nil {
		return scriptbundle.Snapshot{}, fmt.Errorf("query active script dependencies: %w", err)
	}
	type scriptDependency struct {
		Name           string  `db:"name"`
		DependencyName string  `db:"dependency_script_name"`
		DependencyHash *string `db:"dependency_hash"`
	}
	dependencies, err := pgx.CollectRows(rows, pgx.RowToStructByName[scriptDependency])
	if err != nil {
		return scriptbundle.Snapshot{}, fmt.Errorf("read active script dependencies: %w", err)
	}
	for _, dependency := range dependencies {
		hash := ""
		if dependency.DependencyHash != nil {
			hash = *dependency.DependencyHash
		}
		snapshot.Scripts[byName[dependency.Name]].Dependencies[dependency.DependencyName] = hash
	}
	unsafeStableScripts, err := readStableScriptsWithUnpinnedDependencies(
		ctx,
		tx,
		tenantUUID,
		snapshot.Generation,
	)
	if err != nil {
		return scriptbundle.Snapshot{}, fmt.Errorf(
			"read stable script dependency state: %w",
			err,
		)
	}
	snapshot.StableScriptsWithUnpinnedDependencies = unsafeStableScripts
	if err = tx.Commit(ctx); err != nil {
		return scriptbundle.Snapshot{}, fmt.Errorf("commit read-only plan transaction: %w", err)
	}
	return snapshot, nil
}
