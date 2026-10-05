// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package signalstore

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/pgxutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

type getOptions struct {
	tenantUUID   uuid.UUID
	names        []string
	kinds        []string
	wfIDFilter   pgxutil.ColumnFilter
	runIDs       []string
	metadata     map[string]any
	page         int
	pageSize     int
	attemptLimit int
}

func newGetOptions(ctx context.Context, opts ...GetOption) *getOptions {
	o := &getOptions{
		tenantUUID: tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}
	o.Apply(opts...)
	return o
}

func (o *getOptions) Apply(opts ...GetOption) {
	for _, opt := range opts {
		opt(o)
	}
}

func (o *getOptions) where() (string, pgx.NamedArgs) {
	wheres := []string{"tenant_uuid = @tenant_uuid"}
	args := pgx.NamedArgs{
		"tenant_uuid": o.tenantUUID,
	}
	if len(o.names) > 0 {
		wheres = append(wheres, "id = any (@ids)")
		args["ids"] = o.names
	}
	if len(o.kinds) > 0 {
		wheres = append(wheres, "kind = any (@kinds)")
		args["kinds"] = o.kinds
	}
	if o.wfIDFilter != nil {
		cond, filterArgs := o.wfIDFilter.SQLCondition("workflow_id", "wfIDFilter")
		wheres = append(wheres, cond)
		maps.Copy(args, filterArgs)
	}
	if len(o.runIDs) > 0 {
		wheres = append(wheres, "run_id = any (@runIDs)")
		args["runIDs"] = o.runIDs
	}
	if o.attemptLimit > 0 {
		wheres = append(wheres, "attempts < @attemptLimit")
		args["attemptLimit"] = o.attemptLimit
	}
	return fmt.Sprintf(" WHERE %s", strings.Join(wheres, " AND ")), args
}

func (o *getOptions) pages() (string, pgx.NamedArgs) {
	if o.pageSize == 0 {
		return "", nil
	}
	offset := (o.page - 1) * o.pageSize
	return " LIMIT @pagesize OFFSET @offset", pgx.NamedArgs{
		"offset":   offset,
		"pagesize": o.pageSize,
	}
}

type GetOption func(*getOptions)

func WithName(name string) GetOption {
	return func(cfg *getOptions) {
		cfg.names = append(cfg.names, name)
	}
}

func WithKind(kind string) GetOption {
	return func(cfg *getOptions) {
		cfg.kinds = append(cfg.kinds, kind)
	}
}

// WithWorkflowIDFilter filters signals by workflow ID using a ColumnFilter (can
// support exact matches, SLURM syntax, etc).
// This should only be called ONCE; only the last configured filter is applied!
func WithWorkflowIDFilter(cf pgxutil.ColumnFilter) GetOption {
	return func(cfg *getOptions) {
		cfg.wfIDFilter = cf
	}
}

func WithRunID(runID string) GetOption {
	return func(cfg *getOptions) {
		cfg.runIDs = append(cfg.runIDs, runID)
	}
}

func WithAttemptLimit(limit int) GetOption {
	return func(cfg *getOptions) {
		cfg.attemptLimit = limit
	}
}

func Paginated(page, size int) GetOption {
	return func(cfg *getOptions) {
		cfg.page = page
		cfg.pageSize = size
	}
}
