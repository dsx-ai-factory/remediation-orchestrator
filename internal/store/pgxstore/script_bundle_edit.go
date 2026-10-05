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
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

// ReadBundlePayload never mixes an editor's content with another generation.
func (p *PGXStore) ReadBundlePayload(ctx context.Context, tenantUUID uuid.UUID) (scriptbundle.ScriptBundlePayload, int64, error) {
	tx, err := p.p.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return scriptbundle.ScriptBundlePayload{}, 0, fmt.Errorf("begin script edit snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	payload := scriptbundle.ScriptBundlePayload{
		SchemaVersion: scriptbundle.PayloadSchemaVersion,
		Manifest: scriptbundle.ScriptBundleManifest{
			SchemaVersion: scriptbundle.ManifestSchemaVersion,
			Scripts:       scriptbundle.ScriptSelection{Root: scriptbundle.DefaultScriptsRoot},
		},
	}
	var generation int64
	var managed bool
	var manifest []byte
	err = tx.QueryRow(ctx, `
		SELECT tenant.script_generation, tenant.active_script_release_id IS NOT NULL,
		       release.manifest
		FROM tenants tenant
		LEFT JOIN script_releases release
		  ON release.tenant_uuid = tenant.uuid AND release.id = tenant.active_script_release_id
		WHERE tenant.uuid = @tenant_uuid AND tenant.deleted_at IS NULL`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID},
	).Scan(&generation, &managed, &manifest)
	if errors.Is(err, pgx.ErrNoRows) {
		return scriptbundle.ScriptBundlePayload{}, 0, tenantstore.ErrTenantNotFound
	}
	if err != nil {
		return scriptbundle.ScriptBundlePayload{}, 0, fmt.Errorf("read script edit state: %w", err)
	}
	if managed {
		if err = json.Unmarshal(manifest, &payload.Manifest); err != nil {
			return scriptbundle.ScriptBundlePayload{}, 0, fmt.Errorf("decode active script manifest: %w", err)
		}
	}
	// Legacy storage predates bundle limits. Bound rows and individual contents
	// before reading them into memory, rather than truncating a candidate silently.
	rows, err := tx.Query(ctx, `
		SELECT name, CASE WHEN octet_length(contents) <= @max_script_bytes THEN contents END
		FROM tenant_visible_scripts
		WHERE tenant_uuid = @tenant_uuid
		ORDER BY name
		LIMIT @max_rows`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "max_script_bytes": scriptbundle.MaxScriptBytes, "max_rows": scriptbundle.MaxScriptCount + 1},
	)
	if err != nil {
		return scriptbundle.ScriptBundlePayload{}, 0, fmt.Errorf("query editable scripts: %w", err)
	}
	count, totalBytes := 0, 0
	payload.Files, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (scriptbundle.ScriptBundleFile, error) {
		var name string
		var content *string
		if scanErr := row.Scan(&name, &content); scanErr != nil {
			return scriptbundle.ScriptBundleFile{}, fmt.Errorf("read editable script: %w", scanErr)
		}
		if content == nil || count >= scriptbundle.MaxScriptCount {
			return scriptbundle.ScriptBundleFile{}, fmt.Errorf("%w: current scripts exceed bundle limits", scriptbundlerelease.ErrInvalidBundle)
		}
		totalBytes += len(*content)
		if totalBytes > scriptbundle.MaxBundleScriptBytes {
			return scriptbundle.ScriptBundleFile{}, fmt.Errorf("%w: current scripts exceed bundle limits", scriptbundlerelease.ErrInvalidBundle)
		}
		count++
		return scriptbundle.ScriptBundleFile{Path: payload.Manifest.Scripts.Root + "/" + name, Content: *content}, nil
	})
	if err != nil {
		return scriptbundle.ScriptBundlePayload{}, 0, fmt.Errorf("read editable scripts: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return scriptbundle.ScriptBundlePayload{}, 0, fmt.Errorf("commit script edit snapshot: %w", err)
	}
	return payload, generation, nil
}
