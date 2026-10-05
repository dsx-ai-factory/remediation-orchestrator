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

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

// withLegacyScriptMutation serializes legacy writes with release activation.
// This prevents legacy paths from changing scripts after a release becomes active.
func (p *PGXStore) withLegacyScriptMutation(
	ctx context.Context,
	mutation func(context.Context) error,
) error {
	return p.withLockedTenantScriptState(ctx, func(txCtx context.Context, managed bool) error {
		if managed {
			return store.ErrScriptsManaged
		}
		tenantUUID := tenantcontext.ResolveUUIDFromContext(txCtx)
		querier := p.getQuerier(txCtx)
		// Make active plans stale before changing legacy scripts.
		if _, err := querier.Exec(txCtx, `
			UPDATE tenants
			SET script_generation = script_generation + 1
			WHERE uuid = @tenant_uuid
			  AND deleted_at IS NULL`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID},
		); err != nil {
			return fmt.Errorf("advance script generation: %w", err)
		}
		return mutation(txCtx)
	})
}

func (p *PGXStore) withLockedTenantScriptState(
	ctx context.Context,
	apply func(context.Context, bool) error,
) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	locked := func(txCtx context.Context) error {
		txCtx = tenantcontext.WithTenantUUIDInContext(txCtx, tenantUUID.String())
		var managed bool
		// Lock the tenant and report whether a release manages its scripts.
		err := p.getQuerier(txCtx).QueryRow(txCtx, `
			SELECT active_script_release_id IS NOT NULL
			FROM tenants
			WHERE uuid = @tenant_uuid
			  AND deleted_at IS NULL
			FOR UPDATE`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID},
		).Scan(&managed)
		if errors.Is(err, pgx.ErrNoRows) {
			return store.ErrRowNotFound
		}
		if err != nil {
			return fmt.Errorf("lock tenant script state: %w", err)
		}
		return apply(txCtx, managed)
	}
	if _, ok := ctx.Value(txCtxKey{}).(pgx.Tx); ok {
		return locked(ctx)
	}
	return p.RunInTransaction(ctx, locked)
}
