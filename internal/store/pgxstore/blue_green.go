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

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

// Blue-Green Deployment Implementation

// GetScriptVersionConfig retrieves the configuration for a specific script version
func (p *PGXStore) GetScriptVersionConfig(ctx context.Context, scriptID uuid.UUID) (*store.ScriptVersionConfig, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	q := p.getQuerier(ctx)
	query := `
		SELECT svc.script_id, svc.script_name, svc.designation, svc.traffic_percentage, svc.updated_at, svc.updated_by
		FROM script_versions_config svc
		INNER JOIN scripts s ON s.id = svc.script_id
		WHERE svc.script_id = @scriptID
			AND s.archived_at IS NULL
			AND s.tenant_uuid = @tenant_uuid`

	rows, err := q.Query(ctx, query, pgx.NamedArgs{
		"scriptID":    scriptID,
		"tenant_uuid": tenantUUID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query version config: %w", err)
	}
	defer rows.Close()

	scriptVersionConfig, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[store.ScriptVersionConfig])
	if err != nil {
		return nil, fmt.Errorf("failed to get version config: %w", err)
	}
	return &scriptVersionConfig, nil
}

// GetActiveWorkflowCountForScript queries script_workflow_runs for active workflows.
// No tenant filter needed here -- scriptID is already tenant-scoped by the caller.
func (p *PGXStore) GetActiveWorkflowCountForScript(ctx context.Context, scriptID uuid.UUID) (int, error) {
	q := p.getQuerier(ctx)
	var count int
	err := q.QueryRow(ctx, `
		SELECT COUNT(DISTINCT run_id)
		FROM script_workflow_runs
		WHERE script_id = @scriptID AND status = 'RUNNING'`,
		pgx.NamedArgs{
			"scriptID": scriptID,
		}).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count active workflows: %w", err)
	}
	return count, nil
}

// GetStableAndLatestVersions retrieves the stable and latest versions for a script
func (p *PGXStore) GetStableAndLatestVersions(ctx context.Context, scriptName string) (stable *store.ScriptVersionInfo, latest *store.ScriptVersionInfo, err error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	// Return the active script and eligible stable history; hide staged releases.
	// Legacy stable scripts remain visible for blue/green compatibility.
	query := `
		SELECT
			s.id, s.created_at, s.name, s.contents, s.contents_sha256,
			s.archived_at,
			COALESCE(s.created_by, '') AS created_by,
			COALESCE(s.archived_by, '') AS archived_by,
			s.tenant_uuid,
			svc.designation, svc.traffic_percentage, svc.updated_at, svc.updated_by,
			COALESCE((SELECT COUNT(DISTINCT run_id) FROM script_workflow_runs
			          WHERE script_id = s.id AND status = 'RUNNING'), 0) AS active_workflow_count
		FROM script_versions_config svc
		INNER JOIN scripts s ON s.id = svc.script_id
		INNER JOIN tenants tenant
			ON tenant.uuid = s.tenant_uuid
			AND tenant.deleted_at IS NULL
		INNER JOIN tenant_visible_scripts visible
			ON visible.tenant_uuid = s.tenant_uuid
			AND visible.name = s.name
		LEFT JOIN script_releases script_release
			ON script_release.tenant_uuid = s.tenant_uuid
			AND script_release.id = s.script_release_id
		WHERE svc.script_name = @scriptName
			AND s.archived_at IS NULL
			AND s.tenant_uuid = @tenant_uuid
			AND (
				visible.id = s.id
				OR (
					svc.designation = 'stable'
					AND (
						s.script_release_id IS NULL
						OR (
							tenant.active_script_release_id IS NOT NULL
							AND script_release.generation < tenant.script_generation
						)
					)
				)
			)`

	q := p.getQuerier(ctx)
	rows, err := q.Query(ctx, query, pgx.NamedArgs{
		"scriptName":  scriptName,
		"tenant_uuid": tenantUUID,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to query stable and latest versions: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var script scriptrt.Script
		var config store.ScriptVersionConfig
		var activeCount int

		err := rows.Scan(
			&script.ID,
			&script.CreatedAt,
			&script.Name,
			&script.Contents,
			&script.ContentsSHA256,
			&script.ArchivedAt,
			&script.CreatedBy,
			&script.ArchivedBy,
			&script.TenantUUID,
			&config.Designation,
			&config.TrafficPercentage,
			&config.UpdatedAt,
			&config.UpdatedBy,
			&activeCount,
		)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to scan version: %w", err)
		}

		config.ScriptID = script.ID
		config.ScriptName = script.Name

		versionInfo := &store.ScriptVersionInfo{
			Script:              &script,
			Config:              &config,
			ActiveWorkflowCount: activeCount,
		}

		if config.Designation == store.ScriptVersionDesignationStable {
			stable = versionInfo
		}
		if config.Designation == store.ScriptVersionDesignationLatest {
			latest = versionInfo
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("failed to read stable and latest versions: %w", err)
	}

	return stable, latest, nil
}

// UpdateVersionTrafficPercentage updates the traffic percentage for a version (stable or latest)
// and automatically adjusts the complement version to maintain 100% total
func (p *PGXStore) UpdateVersionTrafficPercentage(ctx context.Context, scriptID uuid.UUID, designation store.ScriptVersionDesignation, percentage int, updatedBy string) error {
	if percentage < 0 || percentage > 100 {
		return fmt.Errorf("invalid percentage: %d (must be 0-100)", percentage)
	}
	if designation != store.ScriptVersionDesignationStable && designation != store.ScriptVersionDesignationLatest {
		return fmt.Errorf("invalid designation %q", designation)
	}

	return p.withLockedTenantScriptState(ctx, func(txCtx context.Context, _ bool) error {
		return p.updateVersionTrafficPercentageWithTx(
			txCtx,
			scriptID,
			designation,
			percentage,
			updatedBy,
		)
	})
}

func (p *PGXStore) updateVersionTrafficPercentageWithTx(
	ctx context.Context,
	scriptID uuid.UUID,
	designation store.ScriptVersionDesignation,
	percentage int,
	updatedBy string,
) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	tx := p.getQuerier(ctx).(pgx.Tx)
	script, err := p.GetScript(ctx, scriptID)
	if err != nil {
		return fmt.Errorf("script not found: %w", err)
	}
	scriptName := script.Name

	// Serialize this script's traffic change after locking the tenant.
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext(@scriptName))`, pgx.NamedArgs{
		"scriptName": scriptName,
	})
	if err != nil {
		return fmt.Errorf("failed to acquire advisory lock: %w", err)
	}
	var complementDesignation store.ScriptVersionDesignation
	var complementID uuid.UUID
	var activeID uuid.UUID
	var stableID *uuid.UUID
	// Resolve the active version and any eligible stable version before changing the split.
	activeErr := tx.QueryRow(ctx, `
		SELECT active.id, (
			SELECT svc.script_id
			FROM script_versions_config svc
			JOIN scripts stable ON stable.id = svc.script_id
			JOIN tenants tenant ON tenant.uuid = stable.tenant_uuid AND tenant.deleted_at IS NULL
			LEFT JOIN script_releases release
			  ON release.tenant_uuid = stable.tenant_uuid AND release.id = stable.script_release_id
			WHERE svc.script_name = @scriptName
			  AND svc.designation = 'stable'
			  AND stable.archived_at IS NULL
			  AND stable.tenant_uuid = active.tenant_uuid
			  AND (
				active.id = stable.id
				OR stable.script_release_id IS NULL
				OR (tenant.active_script_release_id IS NOT NULL AND release.generation < tenant.script_generation)
			  )
			LIMIT 1
		)
		FROM tenant_visible_scripts active
		WHERE active.name = @scriptName
		  AND active.tenant_uuid = @tenant_uuid
		LIMIT 1`,
		pgx.NamedArgs{"scriptName": scriptName, "tenant_uuid": tenantUUID},
	).Scan(&activeID, &stableID)
	if errors.Is(activeErr, pgx.ErrNoRows) {
		if designation == store.ScriptVersionDesignationLatest {
			if percentage < 100 {
				return fmt.Errorf("complement version not found and percentage (%d%%) is less than 100", percentage)
			}
			return fmt.Errorf(
				"%w: script %s is not the active latest version",
				store.ErrTrafficPolicyConflict,
				scriptID,
			)
		}
		return fmt.Errorf("no active script named %q", scriptName)
	}
	if activeErr != nil {
		return fmt.Errorf("failed to get active latest version: %w", activeErr)
	}

	if designation == store.ScriptVersionDesignationStable {
		complementDesignation = store.ScriptVersionDesignationLatest
		if activeID != scriptID {
			complementID = activeID
		}
	} else {
		complementDesignation = store.ScriptVersionDesignationStable
		if stableID != nil && *stableID != scriptID {
			complementID = *stableID
		}
		if complementID == uuid.Nil && percentage < 100 {
			return fmt.Errorf("complement version not found and percentage (%d%%) is less than 100", percentage)
		}
	}

	// Pair stable traffic with the active script, never a newer staged script.
	if designation == store.ScriptVersionDesignationStable {
		if activeID != scriptID {
			var canAssignStable bool
			// Allow an older stable version only when it is valid retained history.
			eligibilityErr := tx.QueryRow(ctx, `
				SELECT
					(
						tenant.active_script_release_id IS NULL
						AND s.script_release_id IS NULL
					)
					OR (
						tenant.active_script_release_id IS NOT NULL
						AND (
							s.script_release_id IS NULL
							OR script_release.generation < tenant.script_generation
						)
						AND EXISTS (
							SELECT 1
							FROM script_versions_config existing
							WHERE existing.script_id = s.id
							  AND existing.tenant_uuid = s.tenant_uuid
							  AND existing.designation = 'stable'
						)
					)
				FROM scripts s
				INNER JOIN tenants tenant
					ON tenant.uuid = s.tenant_uuid
					AND tenant.deleted_at IS NULL
				LEFT JOIN script_releases script_release
					ON script_release.tenant_uuid = s.tenant_uuid
					AND script_release.id = s.script_release_id
				WHERE s.id = @scriptID
				  AND s.tenant_uuid = @tenant_uuid`,
				pgx.NamedArgs{"scriptID": scriptID, "tenant_uuid": tenantUUID},
			).Scan(&canAssignStable)
			if eligibilityErr != nil {
				return fmt.Errorf("failed to check stable script eligibility: %w", eligibilityErr)
			}
			if !canAssignStable {
				return fmt.Errorf(
					"%w: script %s is not active or retained stable history",
					store.ErrTrafficPolicyConflict,
					scriptID,
				)
			}
		}
	}
	if designation == store.ScriptVersionDesignationLatest {
		// "Latest" must be the active script, not merely the newest stored version.
		if activeID != scriptID {
			return fmt.Errorf(
				"%w: script %s is not the active latest version",
				store.ErrTrafficPolicyConflict,
				scriptID,
			)
		}
	}

	_, err = tx.Exec(ctx, `
		DELETE FROM script_versions_config
		WHERE script_name = @scriptName
		  AND tenant_uuid = @tenant_uuid`,
		pgx.NamedArgs{
			"scriptName":  scriptName,
			"tenant_uuid": tenantUUID,
		})
	if err != nil {
		return fmt.Errorf("failed to delete existing version config: %w", err)
	}

	insertQuery := `
		INSERT INTO script_versions_config (script_id, script_name, designation, traffic_percentage, updated_at, updated_by, tenant_uuid)
		VALUES (@scriptID, @scriptName, @designation, @percentage, NOW(), @updatedBy, @tenant_uuid)`

	_, err = tx.Exec(ctx, insertQuery, pgx.NamedArgs{
		"scriptID":    scriptID,
		"scriptName":  scriptName,
		"designation": designation,
		"percentage":  percentage,
		"updatedBy":   updatedBy,
		"tenant_uuid": tenantUUID,
	})
	if err != nil {
		return fmt.Errorf("failed to insert version config: %w", err)
	}

	// If there is a complement script version, update its traffic percentage
	if complementID != uuid.Nil {
		complementPercentage := 100 - percentage
		_, err = tx.Exec(ctx, insertQuery, pgx.NamedArgs{
			"scriptID":    complementID,
			"scriptName":  scriptName,
			"designation": complementDesignation,
			"percentage":  complementPercentage,
			"updatedBy":   updatedBy,
			"tenant_uuid": tenantUUID,
		})
		if err != nil {
			return fmt.Errorf("failed to insert complement version config: %w", err)
		}
	}

	return nil
}

// GetRecentWorkflowDistribution returns workflow start counts for stable and latest versions
// Looks back at the N most recent workflow starts for this script
func (p *PGXStore) GetRecentWorkflowDistribution(ctx context.Context, scriptName string, stableID, latestID uuid.UUID, lookbackCount int) (stableCount, latestCount int, err error) {
	if lookbackCount == 0 {
		lookbackCount = 100 // Default: last 100 workflows
	}

	query := `
		WITH recent_workflows AS (
			SELECT script_id
			FROM script_workflow_runs
			WHERE script_name = @scriptName
				AND (script_id = @stableID OR script_id = @latestID)
			ORDER BY started_at DESC
			LIMIT @lookbackCount
		)
		SELECT
			script_id,
			COUNT(*) as count
		FROM recent_workflows
		GROUP BY script_id`

	q := p.getQuerier(ctx)
	rows, err := q.Query(ctx, query, pgx.NamedArgs{
		"scriptName":    scriptName,
		"stableID":      stableID,
		"latestID":      latestID,
		"lookbackCount": lookbackCount,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("failed to query workflow distribution: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var scriptID uuid.UUID
		var count int
		if err := rows.Scan(&scriptID, &count); err != nil {
			continue
		}

		switch scriptID {
		case stableID:
			stableCount = count
		case latestID:
			latestCount = count
		}
	}

	return stableCount, latestCount, nil
}

// ClearStableDesignation removes all blue/green designations for the script
func (p *PGXStore) ClearStableDesignation(ctx context.Context, scriptName string, updatedBy string) error {
	return p.withLockedTenantScriptState(ctx, func(txCtx context.Context, _ bool) error {
		tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(txCtx, tenant.DefaultTenantUUID)
		tx := p.getQuerier(txCtx).(pgx.Tx)

		_, err := tx.Exec(txCtx, `SELECT pg_advisory_xact_lock(hashtext(@scriptName))`, pgx.NamedArgs{
			"scriptName": scriptName,
		})
		if err != nil {
			return fmt.Errorf("failed to acquire advisory lock: %w", err)
		}

		// Clear this tenant's complete traffic split for the script.
		_, err = tx.Exec(txCtx, `DELETE FROM script_versions_config WHERE script_name = @scriptName AND tenant_uuid = @tenant_uuid`, pgx.NamedArgs{
			"scriptName":  scriptName,
			"tenant_uuid": tenantUUID,
		})
		if err != nil {
			return fmt.Errorf("failed to clear designations: %w", err)
		}

		return nil
	})
}
