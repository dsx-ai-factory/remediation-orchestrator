// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// The shared range parser skips empty items. A reset must reject a partial list.
// Match strings.TrimSpace, including Unicode separators and the next-line character.
var emptyPhaseResetItem = regexp.MustCompile(`(^|,|\[)[[:space:]\p{Z}\x{85}]*(,|\]|$)`)

func phaseResetHostnames(nodeList string) ([]string, error) {
	if emptyPhaseResetItem.MatchString(nodeList) {
		return nil, fmt.Errorf("node_list must contain hostnames without empty elements")
	}
	hosts, _, err := pipeline.ExpandPipelineEligibleNodeFilter(nodeList)
	if err != nil {
		return nil, fmt.Errorf("invalid node_list: %w", err)
	}
	if len(hosts) == 0 {
		return nil, fmt.Errorf("node_list must select at least one hostname")
	}
	slices.Sort(hosts)
	return slices.Compact(hosts), nil
}

func (m *Module) phaseResetSelection(ctx workflow.Context, nodeList string) ([]pipeline.PhaseResetTarget, []pipeline.PhaseResetDomain, error) {
	hosts, err := phaseResetHostnames(nodeList)
	if err != nil {
		return nil, nil, err
	}
	ids, byID, missing, err := m.resolveResetTargets(ctx, hosts)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve reset targets: %w", err)
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("hostnames missing from node registry: %s", strings.Join(missing, ", "))
	}
	if len(ids) != len(byID) {
		for i, id := range ids {
			if byID[id] != hosts[i] {
				return nil, nil, fmt.Errorf("hostnames %q and %q resolve to the same node ID %q", hosts[i], byID[id], id)
			}
		}
	}
	membership, err := m.phaseResetDomainsFn(ctx, hosts).Get(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve reset domains: %w", err)
	}
	targets := make([]pipeline.PhaseResetTarget, 0, len(ids))
	for _, id := range ids {
		host := byID[id]
		targets = append(targets, pipeline.PhaseResetTarget{Hostname: host, DatacenterNodeID: id, Domain: membership.DomainByHostname[host]})
	}
	return targets, membership.Domains, nil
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
	targets, domains, err := m.phaseResetSelection(ctx, nodeList)
	if err != nil {
		return nil, err
	}
	var id uuid.UUID
	if err = workflow.SideEffect(ctx, func(workflow.Context) any { return uuid.New() }).Get(&id); err != nil {
		return nil, fmt.Errorf("generate phase reset request ID: %w", err)
	}
	request, err := m.enqueuePhaseResetFn(ctx, pipeline.EnqueuePhaseResetArgs{
		RequestID: id, Scope: registered.Pipelines[index].Scope, Pipeline: name, Phase: target,
		Targets: targets, Domains: domains, RequestedBy: resolveResetCreatedBy(ctx),
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("request phase reset: %w", err)
	}
	return phaseResetResult(request), nil
}

func (m *Module) getResetFromPhaseRequest(ctx workflow.Context, requestID string) (map[string]any, error) {
	id, err := uuid.Parse(requestID)
	if err != nil {
		return nil, fmt.Errorf("invalid phase reset request_id: %w", err)
	}
	request, err := m.getPhaseResetRequestFn(ctx, id).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("get phase reset request: %w", err)
	}
	return phaseResetResult(request), nil
}

func phaseResetResult(r *pipeline.PhaseResetRequest) map[string]any {
	hosts := make([]string, 0, len(r.Targets))
	for _, target := range r.Targets {
		hosts = append(hosts, target.Hostname)
	}
	domains := make([]map[string]any, 0, len(r.Domains))
	for _, d := range r.Domains {
		domains = append(domains, map[string]any{"name": d.Name, "selected": d.Selected, "total": d.Total})
	}
	result := map[string]any{
		"request_id": r.RequestID.String(), "pipeline": r.Pipeline, "phase": string(r.Phase),
		"reset_hostnames": hosts, "domains": domains, "status": r.Status,
		"requested_at": r.RequestedAt.UTC().Format(time.RFC3339Nano), "processed_at": nil,
		"phases": append([]string{}, r.Phases...), "rejection_reason": nil,
	}
	if r.ProcessedAt != nil {
		result["processed_at"] = r.ProcessedAt.UTC().Format(time.RFC3339Nano)
	}
	if r.RejectionReason != nil {
		result["rejection_reason"] = *r.RejectionReason
	}
	return result
}

const phaseResetRequestDoc = "Dictionary with request_id, pipeline, phase, reset_hostnames, domains and status (pending, applied or rejected). " +
	"Each domain reports name, selected and total at submission. requested_at and processed_at are UTC RFC 3339 timestamps. processed_at is None while pending. " +
	"phases lists the applied phases in pass order and is empty otherwise. rejection_reason is None unless rejected."
