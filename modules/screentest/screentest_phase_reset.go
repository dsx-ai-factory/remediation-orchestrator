// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
)

func phaseResetHostnames(nodeList string) ([]string, error) {
	hosts, _, err := pipeline.ExpandPipelineEligibleNodeFilter(nodeList, slurmutil.RejectEmptyItems)
	if err != nil {
		return nil, fmt.Errorf("invalid node_list: %w", err)
	}
	if len(hosts) == 0 {
		return nil, fmt.Errorf("node_list must select at least one hostname")
	}
	slices.Sort(hosts)
	return slices.Compact(hosts), nil
}

func (m *Module) phaseResetSelection(ctx workflow.Context, nodeList string) ([]pipeline.PhaseResetDomain, error) {
	hosts, err := phaseResetHostnames(nodeList)
	if err != nil {
		return nil, err
	}
	ids, byID, missing, err := m.resolveResetTargets(ctx, hosts)
	if err != nil {
		return nil, fmt.Errorf("resolve reset targets: %w", err)
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("hostnames missing from node registry: %s", strings.Join(missing, ", "))
	}
	if len(ids) != len(byID) {
		for i, id := range ids {
			if byID[id] != hosts[i] {
				return nil, fmt.Errorf("hostnames %q and %q resolve to the same node ID %q", hosts[i], byID[id], id)
			}
		}
	}
	membership, err := m.phaseResetDomainsFn(ctx, phaseResetDomainsArgs{HostnameByID: byID}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve reset domains: %w", err)
	}
	return membership.Domains, nil
}

func (m *Module) requestResetFromPhase(ctx workflow.Context, name, phase, nodeList string) (map[string]any, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("pipeline name is required")
	}
	target := pipeline.NormalizePhaseToken(phase)
	if !target.Valid() || target == pipeline.PhaseNone {
		return nil, fmt.Errorf("invalid reset phase %q", phase)
	}

	// Only the running tick can determine membership and successors. The registry
	// gives us the stable scope that should consume this request after a rename.
	registered, err := m.listPipelinesFn(ctx, pipeline.ListPipelinesArgs{}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolve pipeline: %w", err)
	}
	index := slices.IndexFunc(registered.Pipelines, func(p pipeline.PipelineRegistration) bool { return p.Name == name })
	if index < 0 {
		return nil, fmt.Errorf("unknown pipeline %q", name)
	}
	domains, err := m.phaseResetSelection(ctx, nodeList)
	if err != nil {
		return nil, err
	}
	var id uuid.UUID
	if err = workflow.SideEffect(ctx, func(workflow.Context) any { return uuid.New() }).Get(&id); err != nil {
		return nil, fmt.Errorf("generate phase reset request ID: %w", err)
	}
	args, err := (pipeline.EnqueuePhaseResetArgs{
		RequestID: id, Scope: registered.Pipelines[index].Scope, Pipeline: name, Phase: target,
		Domains: domains, RequestedBy: resolveResetCreatedBy(ctx),
	}).RequestArgs()
	if err != nil {
		return nil, fmt.Errorf("encode phase reset: %w", err)
	}
	request, err := m.enqueuePipelineRequestFn(ctx, args).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("request phase reset: %w", err)
	}
	return pipelineRequestResult(request), nil
}

func (m *Module) getPipelineRequest(ctx workflow.Context, requestID string) (map[string]any, error) {
	id, err := uuid.Parse(requestID)
	if err != nil {
		return nil, fmt.Errorf("invalid pipeline request_id: %w", err)
	}
	request, err := m.getPipelineRequestFn(ctx, pipeline.GetRequestArgs{RequestID: id}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("get pipeline request: %w", err)
	}
	return pipelineRequestResult(request), nil
}

func pipelineRequestResult(r *pipeline.Request) map[string]any {
	result := map[string]any{
		"request_id": r.RequestID.String(), "pipeline": r.Pipeline, "kind": r.Kind, "status": string(r.Status),
		"requested_at": r.RequestedAt.UTC().Format(time.RFC3339Nano), "processed_at": nil,
		"payload": nil, "result": nil, "failure_reason": nil,
	}
	if r.ProcessedAt != nil {
		result["processed_at"] = r.ProcessedAt.UTC().Format(time.RFC3339Nano)
	}
	if r.FailureReason != nil {
		result["failure_reason"] = *r.FailureReason
	}
	// Only expose fields the operator needs. The stored selection includes internal IDs.
	switch r.Kind {
	case pipeline.RequestResetFromPhase:
		input, err := pipeline.DecodePhaseReset(r.Payload)
		if err != nil {
			return result
		}
		result["payload"] = phaseResetSummary(input)
		if r.Status == pipeline.RequestStatusApplied {
			var applied pipeline.PhaseResetResult
			if json.Unmarshal(r.Result, &applied) == nil && len(applied.Phases) > 0 {
				result["result"] = map[string]any{"phases": applied.Phases}
			}
		}
	}
	return result
}

func phaseResetSummary(input pipeline.PhaseResetPayload) map[string]any {
	hosts := []string{}
	domains := make([]map[string]any, 0, len(input.Domains))
	for _, d := range input.Domains {
		domains = append(domains, map[string]any{"name": d.Name, "selected": len(d.Targets), "total": d.Total})
		for _, target := range d.Targets {
			hosts = append(hosts, target.Hostname)
		}
	}
	slices.Sort(hosts)
	return map[string]any{"phase": string(input.Phase), "reset_hostnames": hosts, "domains": domains}
}

const pipelineRequestDoc = "Dictionary with request_id, pipeline, kind, status (pending, applied or failed), payload, result and failure_reason. " +
	"requested_at and processed_at are UTC RFC 3339 timestamps. processed_at is None while pending. failure_reason is set only on failure. " +
	"For reset_from_phase, payload contains phase, reset_hostnames and domains with name, selected and total at submission. " +
	"An unsupported kind or unreadable payload returns None for payload and result. An applied reset returns result with phases in pass order. Otherwise result is None."
