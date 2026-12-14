// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// Memo field keys match Screentest's workflow metadata.
const (
	memoKeyScriptName     = "ScriptName"
	memoKeyEntrypointName = "EntrypointName"
)

// callbackExecution identifies the workflow that accepted the triggering fact.
type callbackExecution struct {
	WorkflowID string
	RunID      string
}

// startScreenTest is the Starlark binding for launching an accepted callback's test.
// It starts the tracking workflow as a child and returns once that child has started.
func (m *Module) startScreenTest(ctx workflow.Context, scriptName, workflowName string, fact map[string]any, launchArgs map[string]any, customWorkflowIDPrefix string) (string, error) {
	if len(fact) == 0 {
		return "", fmt.Errorf("context must contain a provider observation")
	}
	if strings.TrimSpace(scriptName) == "" || strings.TrimSpace(workflowName) == "" {
		return "", fmt.Errorf("script_name and workflow_name are required")
	}
	execution := workflow.GetInfo(ctx).WorkflowExecution
	callback := callbackExecution{WorkflowID: execution.ID, RunID: execution.RunID}
	options := screenTestLaunchOptions{
		ScriptName: scriptName, WorkflowName: workflowName, LaunchArgs: launchArgs,
		CustomWorkflowIDPrefix: customWorkflowIDPrefix,
	}
	var id string
	if err := workflow.SideEffect(ctx, func(workflow.Context) any { return uuid.NewString() }).Get(&id); err != nil {
		return "", err
	}
	prefix := customWorkflowIDPrefix
	if prefix == "" {
		prefix = scriptName
	}
	suffix := strings.ReplaceAll(id, "-", "")
	scoped, err := m.tenantWorkflowExecutor.ResolveIDInWorkflow(ctx, workflowexec.LogicalID(suffix))
	if err != nil {
		return "", err
	}
	namespace := strings.TrimSuffix(scoped, suffix)
	// Preserve the tenant scope and leave room for the test child's "-test" suffix.
	budget := MaxWorkflowIDLength - len(namespace) - len("-test")
	if budget < len(suffix) {
		return "", fmt.Errorf("tenant namespace leaves insufficient room for a screen test workflow ID")
	}
	workflowID := namespace + runeBoundaryPrefix("screentestfact-"+prefix+"-"+workflowName+"-", budget-len(suffix)) + suffix

	// Match Screentest's async child context so callback cleanup cannot cancel the test.
	childParentCtx, _ := workflow.NewDisconnectedContext(ctx)
	childResultFut, err := m.tenantWorkflowExecutor.ExecuteChild(childParentCtx, workflowexec.TenantChildRequest{
		ID: workflowexec.LogicalID(workflowID),
		Options: workflow.ChildWorkflowOptions{
			TaskQueue: core.ScriptWorkflowName,
			Memo: map[string]any{
				memoKeyScriptName:     scriptName,
				memoKeyEntrypointName: workflowName,
			},
			ParentClosePolicy: enums.PARENT_CLOSE_POLICY_ABANDON,
		},
	}, RunWorkflowName, runScreenTestArgs{ID: id, Context: callback, Options: options})
	if err != nil {
		return "", fmt.Errorf("failed to prepare screen test child workflow: %w", err)
	}
	var childWE workflow.Execution
	if err := childResultFut.GetChildWorkflowExecution().Get(childParentCtx, &childWE); err != nil {
		return "", err
	}
	return childWE.ID, nil
}

func invalidFact(message string, err error) error {
	return temporal.NewNonRetryableApplicationError(message, "InvalidScreenTestFact", err)
}
