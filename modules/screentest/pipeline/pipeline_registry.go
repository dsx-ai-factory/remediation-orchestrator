// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// EncodeSpec encodes a spec dict the way the pipeline registry records it.
// Map keys marshal sorted, so one dict has one encoding however the script
// built it. The dict is encoded before any parsing, so a recorded spec is the
// script's own whatever the parser does
func EncodeSpec(raw map[string]any) ([]byte, error) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("pipeline spec is not plain data: %w", err)
	}
	return encoded, nil
}

// RegisterPipelineArgs is one tick's pipeline as the registry records it.
// Spec comes from EncodeSpec in workflow code, so the activity stores the
// script's bytes rather than a re-encoding of a decoded dict
type RegisterPipelineArgs struct {
	Scope           PipelineScope
	ScriptID        uuid.UUID
	Name            string
	RunSelectionTag string
	Spec            []byte
}

// PipelineNameTakenError refuses a pipeline a name another pipeline holds:
// pages select a pipeline by its name
type PipelineNameTakenError struct {
	Name   string
	Scope  PipelineScope
	Holder PipelineScope
}

func (e *PipelineNameTakenError) Error() string {
	return fmt.Sprintf("pipeline %s/%s: pipeline name %q is already registered by %s/%s; rename one",
		e.Scope.ScriptName, e.Scope.EntrypointName, e.Name, e.Holder.ScriptName, e.Holder.EntrypointName)
}

// RunSelectionTagTakenError refuses a pipeline a tag another pipeline holds:
// runs keep their tag, so a shared tag would mix two pipelines' evidence
type RunSelectionTagTakenError struct {
	Tag    string
	Scope  PipelineScope
	Holder PipelineScope
}

func (e *RunSelectionTagTakenError) Error() string {
	return fmt.Sprintf("pipeline %s/%s: run selection tag %q is already registered by %s/%s; give each pipeline its own",
		e.Scope.ScriptName, e.Scope.EntrypointName, e.Tag, e.Holder.ScriptName, e.Holder.EntrypointName)
}

// RegisterPipeline records a pipeline and the spec it ticks with in one
// transaction. Re-registering an unchanged pipeline writes nothing, and a
// spec row is written once per script version
func RegisterPipeline(ctx context.Context, db txBeginner, args RegisterPipelineArgs) error {
	tenantUUID, err := resolveTenantFromContext(ctx)
	if err != nil {
		return fmt.Errorf("register pipeline: %w", err)
	}
	if err = args.Scope.Validate(); err != nil {
		return fmt.Errorf("register pipeline: %w", err)
	}
	if args.ScriptID == uuid.Nil {
		return fmt.Errorf("register pipeline %s/%s: no script id", args.Scope.ScriptName, args.Scope.EntrypointName)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("register pipeline %s/%s: begin: %w", args.Scope.ScriptName, args.Scope.EntrypointName, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	key := pgx.NamedArgs{
		"tenant_uuid":     tenantUUID,
		"script_name":     args.Scope.ScriptName,
		"entrypoint_name": args.Scope.EntrypointName,
		"name":            args.Name,
		"tag":             args.RunSelectionTag,
	}
	// looked up before the write, because a unique violation aborts the
	// transaction the lookup would need. Two pipelines racing for one name
	// or tag fail the loser on the index instead, and its retry lands here
	holder, err := otherPipelineHolding(ctx, tx, "name = @name", key)
	switch {
	case err == nil:
		return &PipelineNameTakenError{Name: args.Name, Scope: args.Scope, Holder: holder}
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("register pipeline %s/%s: read name holder: %w", args.Scope.ScriptName, args.Scope.EntrypointName, err)
	}
	holder, err = otherPipelineHolding(ctx, tx, "run_selection_tag = @tag", key)
	switch {
	case err == nil:
		return &RunSelectionTagTakenError{Tag: args.RunSelectionTag, Scope: args.Scope, Holder: holder}
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("register pipeline %s/%s: read tag holder: %w", args.Scope.ScriptName, args.Scope.EntrypointName, err)
	}

	if _, err = tx.Exec(ctx, `
		INSERT INTO screentest_pipelines (tenant_uuid, script_name, entrypoint_name, name, run_selection_tag)
		VALUES (@tenant_uuid, @script_name, @entrypoint_name, @name, @tag)
		ON CONFLICT (tenant_uuid, script_name, entrypoint_name) DO UPDATE
		SET name = EXCLUDED.name,
		    run_selection_tag = EXCLUDED.run_selection_tag,
		    updated_at = NOW()
		WHERE (screentest_pipelines.name, screentest_pipelines.run_selection_tag)
		      IS DISTINCT FROM (EXCLUDED.name, EXCLUDED.run_selection_tag)`,
		key); err != nil {
		return fmt.Errorf("register pipeline %s/%s: %w", args.Scope.ScriptName, args.Scope.EntrypointName, err)
	}
	// the digest names the exact bytes stored beside it
	sum := sha256.Sum256(args.Spec)
	digest := hex.EncodeToString(sum[:])
	if _, err = tx.Exec(ctx, `
		INSERT INTO screentest_pipeline_specs (tenant_uuid, script_id, script_name, entrypoint_name, spec_digest, spec)
		VALUES (@tenant_uuid, @script_id, @script_name, @entrypoint_name, @digest, @spec::jsonb)
		ON CONFLICT DO NOTHING`,
		pgx.NamedArgs{
			"tenant_uuid":     tenantUUID,
			"script_id":       args.ScriptID,
			"script_name":     args.Scope.ScriptName,
			"entrypoint_name": args.Scope.EntrypointName,
			"digest":          digest,
			"spec":            string(args.Spec),
		}); err != nil {
		return fmt.Errorf("record pipeline %s/%s spec %s: %w", args.Scope.ScriptName, args.Scope.EntrypointName, digest, err)
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("register pipeline %s/%s: commit: %w", args.Scope.ScriptName, args.Scope.EntrypointName, err)
	}
	return nil
}

// otherPipelineHolding is the pipeline other than key's own that matches
// held, or pgx.ErrNoRows when none does
func otherPipelineHolding(ctx context.Context, tx pgx.Tx, held string, key pgx.NamedArgs) (PipelineScope, error) {
	rows, err := tx.Query(ctx, `
		SELECT script_name, entrypoint_name FROM screentest_pipelines
		WHERE tenant_uuid = @tenant_uuid AND `+held+`
		  AND (script_name, entrypoint_name) <> (@script_name, @entrypoint_name)`,
		key)
	if err != nil {
		return PipelineScope{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[PipelineScope])
}
