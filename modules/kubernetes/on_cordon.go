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

type onCordonOpts struct {
	ClusterName string
}

type (
	triggerOnCordonArgs struct {
		ClusterName   string            `json:"cluster_name"`
		Nodes         []*Node           `json:"nodes,omitempty"`
		NodeUIDByName map[string]string `json:"node_uid_by_name,omitempty"`
	}
	triggerOnCordonResult struct {
		triggerOnCordonArgs
		NumWorkflowsLaunched int      `json:"num_workflows_launched"`
		WorkflowsLaunched    []string `json:"workflows_launched"`
		Errors               []string `json:"errors"`
	}
)

func (a *Activities) getCordonedNodeInstances(ctx context.Context, clusterName string) ([]NodeInstance, error) {
	if a.p == nil {
		return nil, fmt.Errorf("database pool is not configured")
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := a.p.Query(ctx,
		`SELECT uid, name
		FROM kubernetes_nodes
		WHERE tenant_uuid = @tenant_uuid
			AND cluster_name = @cluster_name
			AND unschedulable
		ORDER BY name`,
		pgx.NamedArgs{
			"tenant_uuid":  tenantUUID,
			"cluster_name": clusterName,
		})
	if err != nil {
		return nil, fmt.Errorf("couldn't query cordoned node instances: %w", err)
	}

	nodes, err := pgx.CollectRows(rows, pgx.RowToStructByPos[NodeInstance])
	if err != nil {
		return nil, fmt.Errorf("couldn't collect cordoned node instances: %w", err)
	}
	return nodes, nil
}

func (a *Activities) triggerOnCordonWorkflows(ctx context.Context, args triggerOnCordonArgs) (*triggerOnCordonResult, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID).String()
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, tenantUUID)
	nodes, err := a.getCordonedNodeInstances(ctx, args.ClusterName)
	if err != nil {
		return nil, err
	}

	entrypoints, err := a.store.GetLatestEntrypoints(ctx, scriptrt.EntrypointTypeOnCordonNode)
	if err != nil {
		return nil, fmt.Errorf("couldn't get on cordon entrypoints: %w", err)
	}

	workflowsLaunched := make([]string, 0)
	errors := make([]error, 0)

	for _, e := range entrypoints {
		launched, err := a.triggerOnCordonWorkflow(ctx, args.ClusterName, nodes, e)
		if err != nil {
			errors = append(errors, err)
		}
		workflowsLaunched = append(workflowsLaunched, launched...)
	}

	result := &triggerOnCordonResult{
		triggerOnCordonArgs:  triggerOnCordonArgs{ClusterName: args.ClusterName},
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

func (a *Activities) triggerOnCordonWorkflow(ctx context.Context, clusterName string, nodes []NodeInstance, e *scriptrt.Entrypoint) ([]string, error) {
	opts, err := scriptrt.GetEntrypointOpt[onCordonOpts](e, "opts")
	if err != nil {
		return nil, fmt.Errorf("couldn't get opts: %w", err)
	}

	if opts.ClusterName != clusterName {
		return []string{}, nil
	}

	workflowsLaunched := make([]string, 0)
	errors := make([]error, 0)

	for _, node := range nodes {
		if node.UID == "" {
			errors = append(errors, fmt.Errorf("node %s has no UID, skipping on cordon workflow", node.Name))
			activity.GetLogger(ctx).Warn(
				"node has no UID, skipping on cordon workflow",
				"node", node.Name,
				"cluster", clusterName,
			)
			continue
		}
		wfID := GetOnCordonWorkflowID(e.ScriptName(), e.Name(), node.Name, node.UID)
		wfArgs := e.Args()
		wfArgs["node_name"] = node.Name
		wfArgs["cluster_name"] = clusterName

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

		_, err := a.executeWorkflow(ctx, req)
		if err != nil {
			errors = append(errors, fmt.Errorf("couldn't launch for node %s: %w", node.Name, err))
			continue
		}

		workflowsLaunched = append(workflowsLaunched, req.WorkflowID)
	}

	if len(errors) > 0 {
		return workflowsLaunched, fmt.Errorf("couldn't launch some on cordon workflows for %s: %v", e.Name(), errors)
	}

	return workflowsLaunched, nil
}

// GetOnCordonWorkflowID returns the workflow ID for an on_cordon_node workflow.
// Includes the first 8 characters of the node's Kubernetes UID so that a
// delete+recreate of the same node name produces a different workflow ID, while
// re-detecting the same node instance produces the same ID for deduplication.
func GetOnCordonWorkflowID(scriptName, name, nodeName, nodeUID string) string {
	prefix := fmt.Sprintf("%s_%s", scriptrt.EntrypointTypeOnCordonNode, scriptName)
	return fmt.Sprintf("%s-%s-%s-%s", prefix, name, nodeName, truncateNodeUID(nodeUID))
}
