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

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

// ActivateBundleRelease atomically checks and exposes a prepared release.
func (p *PGXStore) ActivateBundleRelease(
	ctx context.Context,
	write scriptbundlerelease.ReleaseWrite,
) (scriptbundlerelease.Deployment, error) {
	var deployment scriptbundlerelease.Deployment
	err := pgx.BeginFunc(ctx, p.p, func(tx pgx.Tx) error {
		var err error
		deployment, err = activatePreparedRelease(ctx, tx, write)
		return err
	})
	return deployment, err
}

func activatePreparedRelease(
	ctx context.Context,
	tx pgx.Tx,
	write scriptbundlerelease.ReleaseWrite,
) (scriptbundlerelease.Deployment, error) {
	// A separate lock statement gives waiters a fresh READ COMMITTED snapshot
	// before they inspect the release committed by the previous lock holder.
	var lockedTenantUUID uuid.UUID
	err := tx.QueryRow(ctx, `
			SELECT tenant.uuid
			FROM tenants tenant
			WHERE tenant.uuid = @tenant_uuid
			  AND tenant.deleted_at IS NULL
			FOR UPDATE OF tenant`,
		pgx.NamedArgs{"tenant_uuid": write.TenantUUID},
	).Scan(&lockedTenantUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return scriptbundlerelease.Deployment{}, tenantstore.ErrTenantNotFound
	}
	if err != nil {
		return scriptbundlerelease.Deployment{}, fmt.Errorf("lock tenant bundle state: %w", err)
	}

	var generation int64
	var activeConfigID *int64
	var activeIdentity bool
	err = tx.QueryRow(ctx, `
			SELECT tenant.script_generation,
			       tenant.active_config_id,
			       COALESCE(
			         release.bundle_digest = decode(@bundle_digest, 'hex')
			         AND release.script_runtime_digest = decode(@runtime_digest, 'hex')
			         AND tenant.active_config_id = @runtime_config_id,
			         FALSE
			       )
			FROM tenants tenant
			LEFT JOIN script_releases release
			  ON release.tenant_uuid = tenant.uuid
			 AND release.id = tenant.active_script_release_id
			WHERE tenant.uuid = @tenant_uuid
			  AND tenant.deleted_at IS NULL`,
		pgx.NamedArgs{
			"tenant_uuid":       write.TenantUUID,
			"bundle_digest":     write.Identity.BundleDigest.String(),
			"runtime_digest":    write.Identity.ScriptRuntimeDigest.String(),
			"runtime_config_id": write.RuntimeConfigID,
		},
	).Scan(
		&generation,
		&activeConfigID,
		&activeIdentity,
	)
	if err != nil {
		return scriptbundlerelease.Deployment{}, fmt.Errorf("read tenant bundle state: %w", err)
	}
	// Editors must acknowledge the current snapshot even for an identical save.
	// Upload retries retain their existing idempotency behavior.
	if write.Source == scriptbundlerelease.SourceEdit && generation != write.BaseGeneration {
		return scriptbundlerelease.Deployment{}, scriptbundlerelease.ErrStaleGeneration
	}
	if activeIdentity {
		return scriptbundlerelease.Deployment{
			Outcome:    scriptbundlerelease.OutcomeAlreadyActive,
			Generation: generation,
		}, nil
	}
	// Retained contents must still belong to this generation, independently of
	// the caller's token. An identical retry above changes no state.
	if generation != write.BaseGeneration || generation != write.PreparedGeneration {
		return scriptbundlerelease.Deployment{}, scriptbundlerelease.ErrStaleGeneration
	}
	if activeConfigID == nil {
		return scriptbundlerelease.Deployment{}, scriptbundlerelease.ErrRuntimeNotConfigured
	}
	if *activeConfigID != write.RuntimeConfigID {
		return scriptbundlerelease.Deployment{}, scriptbundlerelease.ErrStaleGeneration
	}
	trafficPolicies, err := readReleaseTrafficPolicies(
		ctx,
		tx,
		write,
		generation,
	)
	if err != nil {
		return scriptbundlerelease.Deployment{}, err
	}
	unsafeStableScripts, err := readStableScriptsWithUnpinnedDependencies(
		ctx,
		tx,
		write.TenantUUID,
		generation,
	)
	if err != nil {
		return scriptbundlerelease.Deployment{}, err
	}
	if len(unsafeStableScripts) > 0 {
		return scriptbundlerelease.Deployment{}, trafficPolicyConflict(
			unsafeStableScripts[0],
			"stable version has an unpinned dependency",
		)
	}

	newGeneration := generation + 1

	var releaseID uuid.UUID
	err = tx.QueryRow(ctx, `
		INSERT INTO script_releases (
			tenant_uuid,
			generation,
			bundle_digest,
			script_runtime_digest,
			manifest,
			actor_issuer,
			actor_subject
		) VALUES (
			@tenant_uuid,
			@generation,
			decode(@bundle_digest, 'hex'),
			decode(@runtime_digest, 'hex'),
			@manifest,
			@actor_issuer,
			@actor_subject
		)
		RETURNING id`,
		pgx.NamedArgs{
			"tenant_uuid":    write.TenantUUID,
			"generation":     newGeneration,
			"bundle_digest":  write.Identity.BundleDigest.String(),
			"runtime_digest": write.Identity.ScriptRuntimeDigest.String(),
			"manifest":       write.Manifest,
			"actor_issuer":   write.Actor.Issuer,
			"actor_subject":  write.Actor.Subject,
		},
	).Scan(&releaseID)
	if err != nil {
		return scriptbundlerelease.Deployment{}, fmt.Errorf("insert script release: %w", err)
	}

	scriptIDs := make(map[string]uuid.UUID, len(write.Scripts))
	for _, script := range write.Scripts {
		scriptIDs[script.Name] = script.ID
		_, err = tx.Exec(ctx, `
			INSERT INTO scripts (
				id, tenant_uuid, script_release_id, name, contents, created_by
			) VALUES (
				@script_id, @tenant_uuid, @release_id, @name, @contents, @created_by
			)`,
			pgx.NamedArgs{
				"script_id":   script.ID,
				"tenant_uuid": write.TenantUUID,
				"release_id":  releaseID,
				"name":        script.Name,
				"contents":    script.Contents,
				"created_by":  write.Actor.Subject,
			},
		)
		if err != nil {
			return scriptbundlerelease.Deployment{}, fmt.Errorf("insert release script %q: %w", script.Name, err)
		}
	}

	for _, script := range write.Scripts {
		for _, dependencyName := range script.Dependencies {
			dependencyID := scriptIDs[dependencyName]
			_, err = tx.Exec(ctx, `
				INSERT INTO script_dependencies (
					dependent_script_id,
					dependency_script_name,
					dependency_script_id,
					created_by
				) VALUES (
					@script_id, @dependency_name, @dependency_id, @created_by
				)`,
				pgx.NamedArgs{
					"script_id":       script.ID,
					"dependency_name": dependencyName,
					"dependency_id":   dependencyID,
					"created_by":      write.Actor.Subject,
				},
			)
			if err != nil {
				return scriptbundlerelease.Deployment{}, fmt.Errorf("insert dependency %q for script %q: %w", dependencyName, script.Name, err)
			}
		}
	}
	if err = carryForwardReleaseTraffic(ctx, tx, write, trafficPolicies); err != nil {
		return scriptbundlerelease.Deployment{}, err
	}

	for _, entrypoint := range write.Entrypoints {
		_, err = tx.Exec(ctx, `
			INSERT INTO entrypoints_table (entrypoint_type, script_id)
			VALUES (@entrypoint_type, @script_id)`,
			pgx.NamedArgs{
				"entrypoint_type": entrypoint.Type,
				"script_id":       entrypoint.ScriptID,
			},
		)
		if err != nil {
			return scriptbundlerelease.Deployment{}, fmt.Errorf("insert release entrypoint: %w", err)
		}
	}
	if err = reconcileReleaseWorkflows(ctx, tx, write); err != nil {
		return scriptbundlerelease.Deployment{}, err
	}

	tag, err := tx.Exec(ctx, `
		UPDATE tenants
		SET script_generation = @generation,
		    active_script_release_id = @release_id
		WHERE uuid = @tenant_uuid
		  AND deleted_at IS NULL
			  AND script_generation = @base_generation`,
		pgx.NamedArgs{
			"tenant_uuid":     write.TenantUUID,
			"generation":      newGeneration,
			"release_id":      releaseID,
			"base_generation": generation,
		},
	)
	if err != nil {
		return scriptbundlerelease.Deployment{}, fmt.Errorf("activate script release: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return scriptbundlerelease.Deployment{}, scriptbundlerelease.ErrStaleGeneration
	}
	return scriptbundlerelease.Deployment{
		Outcome:    scriptbundlerelease.OutcomeActivated,
		Generation: newGeneration,
	}, nil
}

func reconcileReleaseWorkflows(
	ctx context.Context,
	tx pgx.Tx,
	write scriptbundlerelease.ReleaseWrite,
) error {
	desired := make(map[string]struct{}, len(write.Workflows))
	for _, workflow := range write.Workflows {
		key := workflow.ScriptName + "\x00" + workflow.WorkflowName
		desired[key] = struct{}{}
		_, err := tx.Exec(ctx, `
			INSERT INTO workflows (
				tenant_uuid, script_name, workflow_name, max_concurrency
			) VALUES (
				@tenant_uuid, @script_name, @workflow_name, @max_concurrency
			)
			ON CONFLICT (script_name, workflow_name, tenant_uuid) DO UPDATE
			SET max_concurrency = EXCLUDED.max_concurrency,
			    updated_at = NOW()`,
			pgx.NamedArgs{
				"tenant_uuid":     write.TenantUUID,
				"script_name":     workflow.ScriptName,
				"workflow_name":   workflow.WorkflowName,
				"max_concurrency": workflow.MaxConcurrency,
			},
		)
		if err != nil {
			return fmt.Errorf("upsert release workflow %s/%s: %w", workflow.ScriptName, workflow.WorkflowName, err)
		}
	}

	rows, err := tx.Query(ctx, `
		SELECT script_name, workflow_name
		FROM workflows
		WHERE tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{"tenant_uuid": write.TenantUUID},
	)
	if err != nil {
		return fmt.Errorf("query tenant workflows: %w", err)
	}
	type workflowKey struct {
		ScriptName   string `db:"script_name"`
		WorkflowName string `db:"workflow_name"`
	}
	existing, err := pgx.CollectRows(rows, pgx.RowToStructByName[workflowKey])
	if err != nil {
		return fmt.Errorf("read tenant workflows: %w", err)
	}
	for _, workflow := range existing {
		if _, keep := desired[workflow.ScriptName+"\x00"+workflow.WorkflowName]; keep {
			continue
		}
		args := pgx.NamedArgs{
			"tenant_uuid":   write.TenantUUID,
			"script_name":   workflow.ScriptName,
			"workflow_name": workflow.WorkflowName,
		}
		_, err = tx.Exec(ctx, `
			DELETE FROM circuit_breaker_events
			WHERE tenant_uuid = @tenant_uuid
			  AND script_name = @script_name
			  AND workflow_name = @workflow_name`, args)
		if err != nil {
			return fmt.Errorf("remove stale circuit breaker events for %s/%s: %w", workflow.ScriptName, workflow.WorkflowName, err)
		}
		_, err = tx.Exec(ctx, `
			DELETE FROM circuit_breakers
			WHERE tenant_uuid = @tenant_uuid
			  AND script_name = @script_name
			  AND workflow_name = @workflow_name`, args)
		if err != nil {
			return fmt.Errorf("remove stale circuit breaker for %s/%s: %w", workflow.ScriptName, workflow.WorkflowName, err)
		}
		_, err = tx.Exec(ctx, `
			DELETE FROM workflows
			WHERE tenant_uuid = @tenant_uuid
			  AND script_name = @script_name
			  AND workflow_name = @workflow_name`, args)
		if err != nil {
			return fmt.Errorf("remove stale workflow %s/%s: %w", workflow.ScriptName, workflow.WorkflowName, err)
		}
	}
	return nil
}
