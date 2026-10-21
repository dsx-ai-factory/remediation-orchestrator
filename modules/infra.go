// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package modules

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// Infra is the platform a module is handed at construction, the process
// services plus the tenant's top-level config. It lives in modules because a
// module constructor names it and moduleloader imports every module package.
// A singleton that belongs to one module stays in that module's package.
type Infra struct {
	Pool    *pgxpool.Pool
	Logger  *slog.Logger
	Store   store.Store
	Runtime *scriptrt.Runtime
	// TenantWorkflowExecutor resolves the tenant a workflow runs as. Nil is a
	// wiring bug: workflowexec.MustTenantExecutor panics on it, since a silent
	// single-tenant default would leave a multitenant process unscoped.
	// NoopInfra sets a single-tenant one.
	TenantWorkflowExecutor *workflowexec.TenantExecutor
	// Config is the top-level, module-independent part of the tenant's TOML:
	// datacenter, CSP, hostnames. Constructors read it instead of the parsed
	// file, which stays private to the loader.
	Config Config
	// Core is the process Maestro under the static loader and nil under the
	// dynamic one. A module that needs the process Temporal client or task
	// queue reads it and reports ErrSingleTenantOnly when it is nil.
	Core *core.Maestro
	// WarnUnresolvedName logs that a module name an operator set loads no
	// module. The loader sets it for each build and leaves it nil when the
	// build does not run modules. LoadConfiguredNamed calls it.
	WarnUnresolvedName func(setting, name string)
}

// Maestro is the workflow-flavoured Maestro a constructor hands its module:
// the process one under the static loader, a minimal one otherwise.
func (infra Infra) Maestro(w worker.Worker) *core.Maestro {
	if infra.Core != nil {
		return infra.Core
	}
	return core.NewWorkflowMinimal(infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor)
}

// MaestroCtx is Maestro for context-flavoured operations, which need the
// Temporal client; the minimal form takes it from ctx at call time.
func (infra Infra) MaestroCtx(ctx context.Context, w worker.Worker) *core.Maestro {
	if infra.Core != nil {
		return infra.Core
	}
	return core.NewMinimal(ctx, infra.Store, infra.Runtime, w, infra.TenantWorkflowExecutor)
}

// GetWorkflowArgs reads a workflow's arguments through the process client when
// there is one, else through the client the activity context carries.
func (infra Infra) GetWorkflowArgs(ctx context.Context, workflowID, runID string, out any) error {
	if infra.Core != nil {
		return infra.Core.GetWorkflowArgs(ctx, workflowID, runID, out)
	}
	tc := temporalutil.ClientFromContext(ctx)
	if tc == nil {
		return fmt.Errorf("temporal client missing from context for workflow_id=%s run_id=%s", workflowID, runID)
	}
	return (&core.Maestro{Client: tc}).GetWorkflowArgs(ctx, workflowID, runID, out)
}

// RequireCore gates the modules that only run under the static loader: they
// hold the process Temporal client, start workflows from outside a workflow
// on the process task queue, take the whole Maestro, or keep process-wide
// state keyed by module name. Under the dynamic loader they read as not
// configured, which LoadAll skips.
func (infra Infra) RequireCore(name string) error {
	if infra.Core == nil {
		return fmt.Errorf("%q: %w", name, ErrSingleTenantOnly)
	}
	return nil
}

// NoopInfra returns an Infra with safe defaults for fields that are unavailable
// inside a workflow context. Modules constructed with it produce valid starlark
// bindings; actual work is dispatched via activities to the Temporal worker
// where real infra is available.
func NoopInfra() Infra {
	return Infra{
		Logger:                 slog.New(slog.NewTextHandler(io.Discard, nil)),
		TenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle),
	}
}
