// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/testnames"
)

// PhaseValidator pairs a pipeline phase with the validator whose history counts toward it.
type PhaseValidator struct {
	Phase     PhaseType
	Validator Validator
}

// ResetNodesFromPhaseArgs keeps the node selection and cutoff stable across activity attempts.
type ResetNodesFromPhaseArgs struct {
	PipelineName            string
	Phase                   PhaseType
	DomainByHostname        map[string]string
	DatacenterNodeIDs       []string
	DatacenterNodeHostnames map[string]string
	CreatedBy               string
	ResetAt                 time.Time
}

// ResetNodesFromPhase records one phase reset across all selected nodes and suites.
// The cutoffs also cover tests without history, so a node never needs a synthetic pass or state row.
func ResetNodesFromPhase(ctx context.Context, tx pgx.Tx, args ResetNodesFromPhaseArgs, scope PipelineScope, phases []PhaseValidator) error {
	reset, err := preparePhaseReset(args, scope, phases)
	if err != nil {
		return err
	}
	return reset.apply(ctx, tx)
}

type preparedPhaseReset struct {
	args          ResetNodesFromPhaseArgs
	scope         PipelineScope
	phases        []string
	cutoffs       []insertScreentestResetsArgs
	nodesByDomain map[string][]string
}

func preparePhaseReset(args ResetNodesFromPhaseArgs, scope PipelineScope, phases []PhaseValidator) (*preparedPhaseReset, error) {
	if err := scope.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrResetValidation, err)
	}
	if strings.TrimSpace(args.CreatedBy) == "" || args.ResetAt.IsZero() || len(args.DatacenterNodeIDs) == 0 || len(phases) == 0 {
		return nil, fmt.Errorf("%w: actor, reset time, nodes and phases are required", ErrResetValidation)
	}
	reset := &preparedPhaseReset{args: args, scope: scope, phases: make([]string, 0, len(phases))}
	reset.nodesByDomain = make(map[string][]string)
	for _, id := range args.DatacenterNodeIDs {
		domain := args.DomainByHostname[args.DatacenterNodeHostnames[id]]
		if strings.TrimSpace(domain) == "" {
			return nil, fmt.Errorf("%w: missing topology domain for node %q", ErrResetValidation, id)
		}
		reset.nodesByDomain[domain] = append(reset.nodesByDomain[domain], id)
	}
	for _, part := range phases {
		if !part.Phase.Valid() || part.Phase == PhaseNone {
			return nil, fmt.Errorf("%w: invalid reset phase %q", ErrResetValidation, part.Phase)
		}
		reset.phases = append(reset.phases, string(part.Phase))
		validator := part.Validator
		if strings.TrimSpace(validator.ScriptName) == "" || strings.TrimSpace(validator.WorkflowName) == "" {
			return nil, fmt.Errorf("%w: incomplete validator in phase %s", ErrResetValidation, part.Phase)
		}
		reset.cutoffs = append(reset.cutoffs, insertScreentestResetsArgs{
			Scope: scope, DatacenterNodeIDs: args.DatacenterNodeIDs, ResetAt: args.ResetAt,
			TestScriptName: validator.ScriptName, TestWorkflowName: testnames.NormalizeTestWorkflowName(validator.WorkflowName),
			SuiteName: validator.PhaseName, ResetPhase: part.Phase,
		})
	}
	return reset, nil
}

func (reset *preparedPhaseReset) apply(ctx context.Context, tx pgx.Tx) error {
	args := reset.args
	tenant, err := resolveTenantFromContext(ctx)
	if err != nil {
		return err
	}
	if _, err = getNodeStatesForUpdate(ctx, tx, args.DatacenterNodeIDs, reset.scope); err != nil {
		return err
	}
	handoffs, err := GetNodeLastTransitions(ctx, tx, LatestHandoffArgs(reset.scope, args.DatacenterNodeIDs))
	if err != nil {
		return err
	}
	var away []string
	for _, handoff := range handoffs {
		if handoff.TransitionType == NodeTransitionRoutedToBreakfix {
			host := args.DatacenterNodeHostnames[handoff.DatacenterNodeID]
			if host == "" {
				host = handoff.DatacenterNodeID
			}
			away = append(away, host)
		}
	}
	if len(away) != 0 {
		slices.Sort(away)
		return fmt.Errorf("%w: outstanding breakfix handoff for %s; retry after the pipeline records the return", ErrResetValidation, strings.Join(away, ", "))
	}
	for _, cutoff := range reset.cutoffs {
		if err = insertScreentestResets(ctx, tx, args.CreatedBy, cutoff); err != nil {
			return err
		}
	}
	target := PhaseType(reset.phases[0])
	for _, domain := range slices.Sorted(maps.Keys(reset.nodesByDomain)) {
		if err = InsertResetTransitions(ctx, tx, reset.scope, reset.nodesByDomain[domain], args.DatacenterNodeHostnames, domain, "", args.CreatedBy, target, args.ResetAt); err != nil {
			return err
		}
	}
	return rewindNodeStateFromPhase(ctx, tx, tenant, reset.scope, args.DatacenterNodeIDs, reset.phases, args.ResetAt)
}

// resetPhasesFrom follows pass edges because declaration order can differ from execution order.
func resetPhasesFrom(phases []SpecPhase, target PhaseType) ([]PhaseValidator, error) {
	byName := make(map[PhaseType]SpecPhase, len(phases))
	for _, phase := range phases {
		byName[phase.Name] = phase
	}
	var chain []PhaseValidator
	next := target
	for range phases {
		phase, ok := byName[next]
		if !ok {
			return nil, fmt.Errorf("%w: pipeline declares no phase %q", ErrResetValidation, next)
		}
		chain = append(chain, PhaseValidator{Phase: phase.Name, Validator: phase.Validator})
		if phase.Successor == "" {
			return chain, nil
		}
		next = phase.Successor
	}
	return nil, fmt.Errorf("%w: pass chain from %s never reached a terminal phase", ErrResetValidation, target)
}

// ResetPipelineNodesFromPhase prepares cutoffs from the registered phases before opening the write transaction.
func ResetPipelineNodesFromPhase(ctx context.Context, db txBeginner, args ResetNodesFromPhaseArgs) ([]string, error) {
	p, err := GetPipeline(ctx, db, args.PipelineName)
	if errors.Is(err, errUnknownPipeline) {
		return nil, fmt.Errorf("%w: %w", ErrResetValidation, err)
	}
	if err != nil {
		return nil, err
	}
	if p.Phases == nil {
		return nil, fmt.Errorf("%w: no registered spec for pipeline %q", ErrResetValidation, args.PipelineName)
	}
	phases, err := resetPhasesFrom(p.Phases, args.Phase)
	if err != nil {
		return nil, err
	}
	reset, err := preparePhaseReset(args, p.Pipeline.Scope, phases)
	if err != nil {
		return nil, err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = reset.apply(ctx, tx); err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return reset.phases, nil
}
