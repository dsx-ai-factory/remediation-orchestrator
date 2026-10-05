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
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

type releaseTrafficVersion struct {
	ScriptID   uuid.UUID
	Percentage int
}

type releaseTrafficPolicy struct {
	Stable *releaseTrafficVersion
	Latest *releaseTrafficVersion
}

func readStableScriptsWithUnpinnedDependencies(
	ctx context.Context,
	tx pgx.Tx,
	tenantUUID uuid.UUID,
	currentGeneration int64,
) ([]string, error) {
	rows, err := tx.Query(ctx, `
		WITH RECURSIVE stable_closure(stable_name, script_id) AS (
			SELECT traffic.script_name, stable.id
			FROM script_versions_config traffic
			JOIN scripts stable
			  ON stable.id = traffic.script_id
			 AND stable.tenant_uuid = @tenant_uuid
			 AND stable.name = traffic.script_name
			 AND stable.archived_at IS NULL
			LEFT JOIN tenant_visible_scripts visible
			  ON visible.id = stable.id
			 AND visible.tenant_uuid = @tenant_uuid
			LEFT JOIN script_releases stable_release
			  ON stable_release.id = stable.script_release_id
			 AND stable_release.tenant_uuid = stable.tenant_uuid
			WHERE traffic.tenant_uuid = @tenant_uuid
			  AND traffic.designation = 'stable'
			  AND (
				visible.id IS NOT NULL
				OR stable.script_release_id IS NULL
				OR stable_release.generation < @current_generation
			  )

			UNION

			SELECT closure.stable_name, dependency.id
			FROM stable_closure closure
			JOIN script_dependencies edge
			  ON edge.dependent_script_id = closure.script_id
			JOIN scripts dependency
			  ON dependency.id = edge.dependency_script_id
			 AND dependency.tenant_uuid = @tenant_uuid
			 AND dependency.archived_at IS NULL
			WHERE edge.dependency_script_id IS NOT NULL
		)
		SELECT DISTINCT closure.stable_name
		FROM stable_closure closure
		JOIN script_dependencies edge
		  ON edge.dependent_script_id = closure.script_id
		WHERE edge.dependency_script_id IS NULL
		ORDER BY closure.stable_name`,
		pgx.NamedArgs{
			"tenant_uuid":        tenantUUID,
			"current_generation": currentGeneration,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("query stable script dependencies: %w", err)
	}
	stableScripts, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("read stable script dependencies: %w", err)
	}
	return stableScripts, nil
}

func readReleaseTrafficPolicies(
	ctx context.Context,
	tx pgx.Tx,
	write scriptbundlerelease.ReleaseWrite,
	currentGeneration int64,
) (map[string]releaseTrafficPolicy, error) {
	desired := make(map[string]struct{}, len(write.Scripts))
	for _, script := range write.Scripts {
		desired[script.Name] = struct{}{}
	}
	// Read each policy row with the facts needed to validate it before activation.
	rows, err := tx.Query(ctx, `
		SELECT traffic.script_id,
		       traffic.script_name,
		       traffic.designation::text,
		       traffic.traffic_percentage,
		       COALESCE(
		         traffic.tenant_uuid = @tenant_uuid
		         AND script.tenant_uuid = @tenant_uuid
		         AND script.name = traffic.script_name
		         AND script.archived_at IS NULL,
		         FALSE
		       ),
		       visible.id IS NOT NULL,
		       COALESCE(
		         visible.id IS NOT NULL
		         OR script.script_release_id IS NULL
		         OR script_release.generation < @current_generation,
		         FALSE
		       )
		FROM script_versions_config traffic
		LEFT JOIN scripts script ON script.id = traffic.script_id
		LEFT JOIN tenant_visible_scripts visible
		  ON visible.id = script.id
		 AND visible.tenant_uuid = @tenant_uuid
		LEFT JOIN script_releases script_release
		  ON script_release.id = script.script_release_id
		 AND script_release.tenant_uuid = script.tenant_uuid
		WHERE traffic.tenant_uuid = @tenant_uuid
		   OR script.tenant_uuid = @tenant_uuid
		ORDER BY traffic.script_name, traffic.designation`,
		pgx.NamedArgs{
			"tenant_uuid":        write.TenantUUID,
			"current_generation": currentGeneration,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("query script traffic policy: %w", err)
	}
	defer rows.Close()
	policies := make(map[string]releaseTrafficPolicy)
	for rows.Next() {
		var trafficScriptID uuid.UUID
		var trafficName string
		var designation string
		var percentage int
		var validScript bool
		var visible bool
		var eligibleStable bool
		if err = rows.Scan(
			&trafficScriptID,
			&trafficName,
			&designation,
			&percentage,
			&validScript,
			&visible,
			&eligibleStable,
		); err != nil {
			return nil, fmt.Errorf("read script traffic policy: %w", err)
		}
		if !validScript {
			return nil, trafficPolicyConflict(trafficName, "references an invalid script")
		}
		if _, included := desired[trafficName]; !included {
			return nil, trafficPolicyConflict(trafficName, "is omitted from the bundle")
		}
		if percentage < 0 || percentage > 100 {
			return nil, trafficPolicyConflict(trafficName, "has an invalid percentage")
		}

		policy := policies[trafficName]
		version := &releaseTrafficVersion{ScriptID: trafficScriptID, Percentage: percentage}
		switch designation {
		case "stable":
			if !eligibleStable {
				return nil, trafficPolicyConflict(trafficName, "stable version is not eligible history")
			}
			if policy.Stable != nil {
				return nil, trafficPolicyConflict(trafficName, "has more than one stable version")
			}
			policy.Stable = version
		case "latest":
			if !visible {
				return nil, trafficPolicyConflict(trafficName, "latest version is not active")
			}
			if policy.Latest != nil {
				return nil, trafficPolicyConflict(trafficName, "has more than one latest version")
			}
			policy.Latest = version
		default:
			return nil, trafficPolicyConflict(trafficName, "has an invalid designation")
		}
		policies[trafficName] = policy
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("read script traffic policy: %w", err)
	}
	for name, policy := range policies {
		switch {
		case policy.Stable != nil && policy.Latest != nil:
			if policy.Stable.Percentage+policy.Latest.Percentage != 100 {
				return nil, trafficPolicyConflict(name, "percentages do not total 100")
			}
		case policy.Latest != nil:
			if policy.Latest.Percentage != 100 {
				return nil, trafficPolicyConflict(name, "latest-only policy must be 100 percent")
			}
		}
	}
	return policies, nil
}

func carryForwardReleaseTraffic(
	ctx context.Context,
	tx pgx.Tx,
	write scriptbundlerelease.ReleaseWrite,
	policies map[string]releaseTrafficPolicy,
) error {
	for _, script := range write.Scripts {
		policy, exists := policies[script.Name]
		if !exists {
			continue
		}
		if policy.Latest != nil {
			// Move latest traffic to the new release without changing its percentage.
			tag, err := tx.Exec(ctx, `
				UPDATE script_versions_config
				SET script_id = @new_script_id
				WHERE script_id = @old_script_id
				  AND tenant_uuid = @tenant_uuid`,
				pgx.NamedArgs{
					"new_script_id": script.ID,
					"old_script_id": policy.Latest.ScriptID,
					"tenant_uuid":   write.TenantUUID,
				},
			)
			if err != nil {
				return fmt.Errorf("carry latest traffic for script %q: %w", script.Name, err)
			}
			if tag.RowsAffected() != 1 {
				return trafficPolicyConflict(script.Name, "latest version changed")
			}
			continue
		}
		// Give the new latest version the remainder of the existing stable split.
		// A 100% stable policy therefore gives latest 0%.
		_, err := tx.Exec(ctx, `
			INSERT INTO script_versions_config (
				script_id, script_name, designation, traffic_percentage, updated_by, tenant_uuid
			) VALUES (
				@script_id, @script_name, 'latest', @percentage, @updated_by, @tenant_uuid
			)`,
			pgx.NamedArgs{
				"script_id":   script.ID,
				"script_name": script.Name,
				"percentage":  100 - policy.Stable.Percentage,
				"updated_by":  write.Actor.Subject,
				"tenant_uuid": write.TenantUUID,
			},
		)
		if err != nil {
			return fmt.Errorf("carry stable-only traffic for script %q: %w", script.Name, err)
		}
	}
	return nil
}

func trafficPolicyConflict(scriptName, reason string) error {
	return fmt.Errorf("%w: script %q %s", store.ErrTrafficPolicyConflict, scriptName, reason)
}
