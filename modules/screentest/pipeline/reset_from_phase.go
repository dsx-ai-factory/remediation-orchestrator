// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/testnames"
)

// ResetNodesFromPhaseArgs identifies the selected nodes, first phase to repeat, and evidence cutoff.
type ResetNodesFromPhaseArgs struct {
	Phase                   PhaseType
	DomainByHostname        map[string]string
	DatacenterNodeIDs       []string
	DatacenterNodeHostnames map[string]string
	CreatedBy               string
	ResetAt                 time.Time
}

// ResetNodesFromPhase follows the supplied spec from args.Phase and resets the selected nodes in tx.
// The cutoffs also cover tests without history, so a node never needs a synthetic pass or state row.
func ResetNodesFromPhase(ctx context.Context, tx pgx.Tx, args ResetNodesFromPhaseArgs, scope PipelineScope, spec []SpecPhase) error {
	phases, err := resetPhasesFrom(spec, args.Phase)
	if err != nil {
		return err
	}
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

func preparePhaseReset(args ResetNodesFromPhaseArgs, scope PipelineScope, phases []SpecPhase) (*preparedPhaseReset, error) {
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
	for _, phase := range phases {
		if !phase.Name.Valid() || phase.Name == PhaseNone {
			return nil, fmt.Errorf("%w: invalid reset phase %q", ErrResetValidation, phase.Name)
		}
		reset.phases = append(reset.phases, string(phase.Name))
		validator := phase.Validator
		if strings.TrimSpace(validator.ScriptName) == "" || strings.TrimSpace(validator.WorkflowName) == "" {
			return nil, fmt.Errorf("%w: incomplete validator in phase %s", ErrResetValidation, phase.Name)
		}
		reset.cutoffs = append(reset.cutoffs, insertScreentestResetsArgs{
			Scope: scope, DatacenterNodeIDs: args.DatacenterNodeIDs, ResetAt: args.ResetAt,
			TestScriptName: validator.ScriptName, TestWorkflowName: testnames.NormalizeTestWorkflowName(validator.WorkflowName),
			SuiteName: validator.PhaseName, ResetPhase: phase.Name,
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
		return fmt.Errorf("%w: outstanding remediation handoff for %s; retry after the pipeline records the return", ErrResetValidation, strings.Join(away, ", "))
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
func resetPhasesFrom(phases []SpecPhase, target PhaseType) ([]SpecPhase, error) {
	byName := make(map[PhaseType]SpecPhase, len(phases))
	// A plain validator reads every run of its workflow. Check the whole
	// spec so a cutoff cannot also erase credit from an earlier phase.
	type workflowKey struct{ script, workflow string }
	owners := make(map[workflowKey]SpecPhase, len(phases))
	for _, phase := range phases {
		v := phase.Validator
		key := workflowKey{v.ScriptName, testnames.NormalizeTestWorkflowName(v.WorkflowName)}
		if other, ok := owners[key]; ok && (other.Validator.PhaseName == "" || v.PhaseName == "") {
			return nil, fmt.Errorf("%w: phases %s and %s share evidence for %s/%s", ErrResetValidation, other.Name, phase.Name, key.script, key.workflow)
		}
		owners[key] = phase
		byName[phase.Name] = phase
	}
	var chain []SpecPhase
	next := target
	for range phases {
		phase, ok := byName[next]
		if !ok {
			return nil, fmt.Errorf("%w: pipeline declares no phase %q", ErrResetValidation, next)
		}
		chain = append(chain, phase)
		if phase.Successor == "" {
			return chain, nil
		}
		next = phase.Successor
	}
	return nil, fmt.Errorf("%w: pass chain from %s never reached a terminal phase", ErrResetValidation, target)
}

func resetPipelineFromPhase(ctx context.Context, db txBeginner, args ResetPipelineFromPhaseArgs) error {
	tenantUUID, err := resolveTenantFromContext(ctx)
	if err != nil {
		return fmt.Errorf("reset pipeline from phase: %w", err)
	}
	phases, err := requireRegisteredPipeline(ctx, db, tenantUUID, args.Scope, func(err error) error {
		return fmt.Errorf("%w: %w", ErrResetValidation, err)
	})
	if err != nil {
		return fmt.Errorf("reset pipeline from phase: %w", err)
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return ResetNodesFromPhase(ctx, tx, args.Reset, args.Scope, phases)
	})
}
