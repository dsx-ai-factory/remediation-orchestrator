// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexuslifecycle

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	// AcquireActivity is the durable activity name recorded for dependency admission.
	AcquireActivity = "nexus/acquire"
	// ReconcileWorkflow is the optional workflow type for explicitly scheduled dependency cleanup.
	ReconcileWorkflow = "nexus_lifecycle/reconcile"
	// ScheduleID identifies the deployment-wide reconciliation schedule.
	ScheduleID = "nexus_lifecycle_reconcile"
)

// AcquireArgs records the tenant and service requested by a workflow. Execution
// identifiers come from activity metadata so callers cannot select another run.
type AcquireArgs struct {
	Tenant  string
	Service Service
}

// AcquireResult is the empty successful dependency-admission result.
type AcquireResult struct{}

// AcquireDependency records a dependency once per service per caller run.
// It is an ordinary Nexus module activity. Removing the module can make later
// admission attempts fail through the normal activity-dispatch error path.
func AcquireDependency(ctx workflow.Context, svc Service) error {
	args := AcquireArgs{Tenant: tenantcontext.ExecutionTenantIdentityFromWorkflowContext(ctx).TenantUUID, Service: svc}
	actx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 10 * time.Second, ScheduleToCloseTimeout: time.Minute})
	return workflow.ExecuteActivity(actx, AcquireActivity, args).Get(ctx, nil)
}

// Acquire is the admission activity implementation. Tenant mismatches and missing
// deployment service generations fail without retries; other store failures remain retryable.
func Acquire(ctx context.Context, s Store, in AcquireArgs) (*AcquireResult, error) {
	identity := tenantcontext.ExecutionTenantIdentityFromContext(ctx)
	if in.Tenant == "" || in.Tenant != identity.TenantUUID {
		return nil, temporal.NewNonRetryableApplicationError("Nexus dependency tenant does not match caller", "NexusTenantMismatch", nil)
	}
	info := activity.GetInfo(ctx)
	err := s.Acquire(ctx, in.Tenant, in.Service, Execution{Namespace: info.WorkflowNamespace, WorkflowID: info.WorkflowExecution.ID, RunID: info.WorkflowExecution.RunID})
	if errors.Is(err, ErrUnavailable) {
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "NexusDependencyUnavailable", err)
	}
	return &AcquireResult{}, err
}

// TemporalClient provides exact-run status and termination for reconciliation.
// The client must be bound to the namespace passed to Reconcile.
type TemporalClient interface {
	DescribeWorkflowExecution(context.Context, string, string) (*workflowservice.DescribeWorkflowExecutionResponse, error)
	TerminateWorkflow(context.Context, string, string, string, ...interface{}) error
}

// Reconcile settles dependencies for closed runs even while their deployment
// services remain available. Running callers are terminated only for durable
// accepted retirements, using server-side termination even when a workflow task
// is permanently rejected.
// Registry outages and service connectivity never trigger termination.
// It processes up to 1000 records, returning the number settled and any joined
// per-record errors; failed records remain eligible for a later attempt.
func Reconcile(ctx context.Context, s Store, c TemporalClient, namespace string) (int, error) {
	return reconcileBatch(ctx, s, c, namespace, 1000)
}

func reconcileBatch(ctx context.Context, s Store, c TemporalClient, namespace string, limit int) (int, error) {
	pending, err := s.pending(ctx, namespace, limit, true)
	if err != nil {
		return 0, err
	}
	count := 0
	var errs []error
	for _, p := range pending {
		if err := ctx.Err(); err != nil {
			return count, errors.Join(append(errs, err)...)
		}
		if err := s.checked(ctx, p); err != nil {
			errs = append(errs, err)
			continue
		}
		desc, err := c.DescribeWorkflowExecution(ctx, p.WorkflowID, p.RunID)
		if err == nil {
			if desc.GetWorkflowExecutionInfo() == nil {
				err = fmt.Errorf("empty workflow execution description")
			} else {
				switch desc.GetWorkflowExecutionInfo().GetStatus() {
				case enums.WORKFLOW_EXECUTION_STATUS_RUNNING, enums.WORKFLOW_EXECUTION_STATUS_PAUSED:
					if p.Reason == "" {
						continue
					}
					err = c.TerminateWorkflow(ctx, p.WorkflowID, p.RunID, p.Reason)
				case enums.WORKFLOW_EXECUTION_STATUS_COMPLETED, enums.WORKFLOW_EXECUTION_STATUS_FAILED, enums.WORKFLOW_EXECUTION_STATUS_CANCELED, enums.WORKFLOW_EXECUTION_STATUS_TERMINATED, enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW, enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT:
				default:
					err = fmt.Errorf("unknown workflow execution status")
				}
			}
		}
		var missing *serviceerror.NotFound
		if err != nil && !errors.As(err, &missing) {
			errs = append(errs, fmt.Errorf("reconcile %s/%s: %w", p.WorkflowID, p.RunID, err))
			continue
		}
		if err := s.Settle(ctx, p); err != nil {
			errs = append(errs, err)
			continue
		}
		count++
	}
	return count, errors.Join(errs...)
}

// Register installs admission and reconciliation handlers on w.
// An empty namespace selects "default".
// Explicit hosts and lifecycle test fixtures can install these handlers directly.
func Register(w worker.Worker, s Store, namespace string) {
	w.RegisterActivity(AcquireActivity, func(ctx context.Context, in AcquireArgs) (*AcquireResult, error) { return Acquire(ctx, s, in) })
	RegisterReconciliation(w, s, namespace)
}

// RegisterReconciliation installs an explicitly operated reconciliation workflow.
// The Nexus module normally uses a process-local periodic task for retirement
// reconciliation, separate from its shared discovery workflow.
func RegisterReconciliation(w worker.Worker, s Store, namespace string) {
	if namespace == "" {
		namespace = "default"
	}
	reconcile := temporalutil.RegisterActivity(w, "nexus_lifecycle", "reconcile_dependencies",
		func(ctx context.Context, _ struct{}) (*struct{}, error) {
			_, err := Reconcile(ctx, s, activity.GetClient(ctx), namespace)
			return &struct{}{}, err
		}, temporalutil.Timeout{StartToClose: time.Minute, ScheduleToClose: 5 * time.Minute})
	w.RegisterWorkflow(ReconcileWorkflow, func(ctx workflow.Context) error { _, err := reconcile(ctx, struct{}{}).Get(ctx); return err })
}

// ScheduleRequest describes an optional deployment-wide reconciliation schedule
// for hosts using RegisterReconciliation. The Nexus module does not create it.
func ScheduleRequest(taskQueue string) workflowexec.GlobalScheduleRequest {
	return workflowexec.GlobalScheduleRequest{ID: ScheduleID, ActionID: ScheduleID, Options: client.ScheduleOptions{
		// Existing schedules resume on their next tick; startup must not depend
		// on a separate request to accelerate background reconciliation.
		TriggerImmediately: true,
		Spec:               client.ScheduleSpec{Intervals: []client.ScheduleIntervalSpec{{Every: time.Minute}}},
		Action:             &client.ScheduleWorkflowAction{Workflow: ReconcileWorkflow, TaskQueue: taskQueue},
	}}
}
