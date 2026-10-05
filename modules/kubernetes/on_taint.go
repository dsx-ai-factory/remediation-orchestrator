// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/activity"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

type onTaintOpts struct {
	ClusterName string
	TaintKey    string
}

type (
	triggerOnTaintArgs struct {
		ClusterName   string              `json:"cluster_name"`
		NodesToTaints map[string][]*Taint `json:"nodes_to_taints,omitempty"`
		NodeUIDByName map[string]string   `json:"node_uid_by_name,omitempty"`
	}
	triggerOnTaintResult struct {
		triggerOnTaintArgs
		NumWorkflowsLaunched int      `json:"num_workflows_launched"`
		WorkflowsLaunched    []string `json:"workflows_launched"`
		Errors               []string `json:"errors"`
	}
	taintedNode struct {
		UID    string
		Name   string
		Taints []*Taint
	}
)

func (a *Activities) getTaintedNodes(ctx context.Context, clusterName string) ([]taintedNode, error) {
	if a.p == nil {
		return nil, fmt.Errorf("database pool is not configured")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := a.p.Query(ctx,
		`SELECT uid, name, taints
		FROM kubernetes_nodes
		WHERE tenant_uuid = @tenant_uuid
			AND cluster_name = @cluster_name
			AND jsonb_array_length(taints) > 0
		ORDER BY name`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
		})
	if err != nil {
		return nil, fmt.Errorf("couldn't query tainted nodes: %w", err)
	}

	nodes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[taintedNode])
	if err != nil {
		return nil, fmt.Errorf("couldn't collect tainted nodes: %w", err)
	}
	filtered := make([]taintedNode, 0, len(nodes))
	for _, node := range nodes {
		if hasTaints(node.Taints) {
			filtered = append(filtered, node)
		}
	}
	return filtered, nil
}

func (a *Activities) triggerOnTaintWorkflows(ctx context.Context, args triggerOnTaintArgs) (*triggerOnTaintResult, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID).String()
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, tenantUUID)
	nodes, err := a.getTaintedNodes(ctx, args.ClusterName)
	if err != nil {
		return nil, err
	}

	entrypoints, err := a.store.GetLatestEntrypoints(ctx, scriptrt.EntrypointTypeOnTaintNode)
	if err != nil {
		return nil, fmt.Errorf("couldn't get on taint entrypoints: %w", err)
	}

	workflowsLaunched := make([]string, 0)
	errors := make([]error, 0)

	for _, e := range entrypoints {
		launched, err := a.triggerOnTaintWorkflow(ctx, args.ClusterName, nodes, e)
		if err != nil {
			errors = append(errors, err)
		}
		workflowsLaunched = append(workflowsLaunched, launched...)
	}

	result := &triggerOnTaintResult{
		triggerOnTaintArgs:   triggerOnTaintArgs{ClusterName: args.ClusterName},
		NumWorkflowsLaunched: len(workflowsLaunched),
		WorkflowsLaunched:    workflowsLaunched,
	}

	if len(errors) > 0 {
		result.Errors = make([]string, 0)
		for _, err := range errors {
			result.Errors = append(result.Errors, err.Error())
		}
	}

	return result, nil
}

func (a *Activities) triggerOnTaintWorkflow(ctx context.Context, clusterName string, nodes []taintedNode, e *scriptrt.Entrypoint) ([]string, error) {
	opts, err := scriptrt.GetEntrypointOpt[onTaintOpts](e, "opts")
	if err != nil {
		return []string{}, fmt.Errorf("couldn't get opts: %w", err)
	}

	if opts.ClusterName != clusterName {
		return []string{}, nil
	}

	workflowsLaunched := make([]string, 0)
	errors := make([]error, 0)

	for _, node := range nodes {
		if node.UID == "" {
			errors = append(errors, fmt.Errorf("node %s has no UID, skipping on taint workflow", node.Name))
			activity.GetLogger(ctx).Warn(
				"node has no UID, skipping on taint workflow",
				"node", node.Name,
				"cluster", clusterName,
			)
			continue
		}
		wfID := ""
		wfArgs := e.Args()
		wfArgs["node_name"] = node.Name
		wfArgs["cluster_name"] = clusterName

		if opts.TaintKey == "" {
			wfID = GetOnTaintWorkflowID(e.ScriptName(), e.Name(), node.Name, node.UID, "")
		} else if containsTaint(node.Taints, opts.TaintKey) {
			wfID = GetOnTaintWorkflowID(e.ScriptName(), e.Name(), node.Name, node.UID, opts.TaintKey)
			wfArgs["taint_key"] = opts.TaintKey
		} else {
			continue
		}

		req := core.NewEntrypointWorkflowExecutionRequestFromActivity(
			ctx,
			activity.GetInfo(ctx).TaskQueue,
			&core.FilteredEntrypoint{
				Entrypoint: e,
				WorkflowID: wfID,
				Args:       wfArgs,
			},
			false,
		)

		if _, err := a.executeWorkflow(ctx, req); err != nil {
			errors = append(errors, fmt.Errorf("couldn't launch for node %s: %w", node.Name, err))
			continue
		}

		workflowsLaunched = append(workflowsLaunched, req.WorkflowID)
	}

	if len(errors) > 0 {
		return workflowsLaunched, fmt.Errorf("couldn't launch some on taint workflows for %s: %v", e.Name(), errors)
	}

	return workflowsLaunched, nil
}

// GetOnTaintWorkflowID returns the workflow ID for an on_taint_node workflow.
// Includes the first 8 characters of the node's Kubernetes UID so that a
// delete+recreate of the same node name produces a different workflow ID, while
// re-detecting the same node instance produces the same ID for deduplication.
func GetOnTaintWorkflowID(scriptName, name, nodeName, nodeUID, taintKey string) string {
	prefix := fmt.Sprintf("%s_%s", scriptrt.EntrypointTypeOnTaintNode, scriptName)
	shortUID := truncateNodeUID(nodeUID)
	if taintKey == "" {
		return fmt.Sprintf("%s-%s-%s-%s", prefix, name, nodeName, shortUID)
	}
	return fmt.Sprintf("%s-%s-%s-%s-%s", prefix, name, nodeName, shortUID, taintKey)
}

func containsTaint(taints []*Taint, taintKey string) bool {
	for _, taint := range taints {
		if taint.Key == taintKey {
			return true
		}
	}
	return false
}
