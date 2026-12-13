// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type workloadProbeArgs struct {
	Host       string    `json:"host"`
	TenantUUID uuid.UUID `json:"tenant_uuid"`
	Hostname   string    `json:"hostname"`
}

func (sm *Module) registerWorkloadActivities(w worker.Worker, pollingOverride string) {
	timeout := temporalutil.Timeout{StartToClose: workloadProbeBudget, ScheduleToClose: workloadProbeBudget}
	once := temporalutil.WithActivityMaximumAttempts(1)
	sm.refreshWorkloadFn = temporalutil.RegisterActivity(w, "slurm", "refresh_workload", sm.refreshWorkload, timeout, once)
	sm.workloadCutoffFn = temporalutil.RegisterActivity(w, "slurm", "workload_cutoff", sm.workloadCutoff, temporalutil.DefaultFastTimeout)
	sm.pollWorkloadFn = temporalutil.RegisterActivity(w, "slurm", "poll_workload", sm.pollWorkload,
		temporalutil.DefaultFastTimeout, workloadPollingPolicy(pollingOverride))
	sm.inspectLocalFn = temporalutil.RegisterActivity(w, "slurm", "inspect_local_workload",
		sm.inspectLocalWorkload, timeout, once)
}

func workloadPollingPolicy(override string) temporalutil.ActivityOption {
	if override != "" {
		return pollingRetryPolicy(override)
	}
	return temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{
		InitialInterval: 5 * time.Second, BackoffCoefficient: 1.4, MaximumInterval: 30 * time.Second,
	})
}

func workloadTenant(ctx workflow.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(tenantcontext.FromWorkflowContext(ctx))
	execution, execErr := uuid.Parse(tenantcontext.ExecutionTenantIdentityFromWorkflowContext(ctx).TenantUUID)
	if err != nil || execErr != nil || id == uuid.Nil || execution != id {
		return uuid.Nil, errors.New("Slurm workload requires an unambiguous tenant UUID")
	}
	return id, nil
}

func checkWorkloadTenant(ctx context.Context, expected uuid.UUID) error {
	id, err := uuid.Parse(tenantcontext.FromActivityContext(ctx))
	execution, execErr := uuid.Parse(tenantcontext.ExecutionTenantIdentityFromContext(ctx).TenantUUID)
	if err != nil || execErr != nil || id == uuid.Nil || id != expected || execution != id {
		return temporal.NewNonRetryableApplicationError("Slurm workload tenant mismatch", "WorkloadTenantMismatch", nil)
	}
	return ctx.Err()
}

// InspectNodeWorkload waits for one shared observation before checking the
// compute node. A released allocation can still have live tasks.
func (sm *Module) InspectNodeWorkload(ctx workflow.Context, hostname string) (*NodeWorkload, error) {
	// squeue maps "localhost" to the host running the command.
	if !validResolveIdentifier.MatchString(hostname) || strings.EqualFold(hostname, "localhost") {
		return nil, errors.New("expected one literal Slurm hostname other than localhost")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	id, err := workloadTenant(ctx)
	if err != nil {
		return nil, err
	}
	scheduler := sm.schedulerWorkload(ctx, id, hostname)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	scan, err := withWorkloadBudget(ctx, workloadProbeBudget, func(ctx workflow.Context, deadline time.Time) (*LocalWorkload, error) {
		return sm.localWorkload(ctx, id, hostname, deadline)
	}, func(r *LocalWorkload) bool { return r.Status == workloadBusy })
	if err != nil || scan == nil {
		scan = &LocalWorkload{Status: workloadUnknown, Reason: workloadFailure(err, "local_probe_failed")}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return summarizeWorkload(scheduler, scan), nil
}

func (sm *Module) schedulerWorkload(ctx workflow.Context, id uuid.UUID, hostname string) *SchedulerWorkload {
	settings, err := sm.recordWorkloadSettings(ctx, false)
	if err != nil {
		return &SchedulerWorkload{Status: workloadUnknown, Reason: "workload_settings_unavailable"}
	}
	if !settings.Enabled {
		return &SchedulerWorkload{Status: workloadUnknown, Reason: "workload_sync_disabled"}
	}
	budget := 2 * min(max(settings.Interval, time.Minute), 15*time.Minute/2)
	result, err := withWorkloadBudget(ctx, budget, func(ctx workflow.Context, deadline time.Time) (*SchedulerWorkload, error) {
		cutoff, cutoffErr := sm.workloadCutoffFn(ctx, workloadCutoffArgs{TenantUUID: id},
			temporalutil.WithActivityScheduleToCloseTimeout(budget)).Get(ctx)
		if cutoffErr != nil {
			return nil, cutoffErr
		}
		if cutoff == nil || cutoff.Cutoff.IsZero() {
			return nil, errors.New("missing workload cutoff")
		}
		remaining := deadline.Sub(workflow.Now(ctx))
		if remaining <= 0 || ctx.Err() != nil {
			return nil, context.DeadlineExceeded
		}
		return sm.pollWorkloadFn(ctx, workloadPollArgs{TenantUUID: id, Hostname: hostname, Cutoff: cutoff.Cutoff},
			temporalutil.WithActivityScheduleToCloseTimeout(remaining)).Get(ctx)
	}, func(r *SchedulerWorkload) bool { return r.Status == workloadBusy })
	if err != nil || result == nil {
		return &SchedulerWorkload{Status: workloadUnknown, Reason: workloadFailure(err, "snapshot_unavailable")}
	}
	return result
}

func (sm *Module) localWorkload(ctx workflow.Context, id uuid.UUID, hostname string, deadline time.Time) (*LocalWorkload, error) {
	nodes, err := sm.noderegistry.ListNodesWithFilters(ctx, noderegistry.ListNodesWithFiltersArgs{
		ExactHostnamesFilter: []string{hostname}, SyncStatus: noderegistry.SyncStatusCurrent,
		Page: 1, PageSize: 2,
	})
	// Count and page can see different snapshots. Neither alone proves uniqueness.
	if err != nil || nodes == nil || nodes.Total != 1 || len(nodes.Nodes) != 1 ||
		!currentWorkloadHost(nodes.Nodes[0], id) || nodes.Nodes[0].Hostname != hostname {
		return &LocalWorkload{Status: workloadUnknown, Reason: "target_identity_unverified"}, nil
	}
	host, err := sm.resolveWorkloadHost(ctx, nodes.Nodes[0])
	if err != nil {
		return &LocalWorkload{Status: workloadUnknown, Reason: "target_address_unavailable"}, nil
	}
	remaining := deadline.Sub(workflow.Now(ctx))
	if remaining <= 0 || ctx.Err() != nil {
		return nil, context.DeadlineExceeded
	}
	return sm.inspectLocalFn(ctx, workloadProbeArgs{Host: host, TenantUUID: id, Hostname: hostname},
		temporalutil.WithActivityStartToCloseTimeout(remaining), temporalutil.WithActivityScheduleToCloseTimeout(remaining)).Get(ctx)
}

func currentWorkloadHost(n *noderegistry.DatacenterNode, id uuid.UUID) bool {
	return n != nil && n.TenantUUID == id && n.Sync.Status == noderegistry.SyncStatusCurrent && strings.TrimSpace(n.DatacenterNodeID) != ""
}

func (sm *Module) resolveWorkloadHost(ctx workflow.Context, node *noderegistry.DatacenterNode) (string, error) {
	// Passing the node ID would fetch a newer row whose control tag or
	// compute hostname we haven't verified.
	host, err := sm.ssh.ResolveHostAddress(ctx, "", node.Hostname, node.IP)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(host) == "" {
		return "", errors.New("missing SSH target address")
	}
	return host, nil
}

const workloadSSHTimeoutType = "SlurmWorkloadSSHConnectionTimeout"

func workloadFailure(err error, reason string) string {
	if temporal.IsTimeoutError(err) || errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if app, ok := errors.AsType[*temporal.ApplicationError](err); ok {
		// The poll can return its last pending failure when the next
		// retry would exceed ScheduleToClose.
		switch app.Type() {
		case workloadSSHTimeoutType, workloadPendingType:
			return "timeout"
		case workloadSyncDisabledType:
			return "workload_sync_disabled"
		}
	}
	return reason
}

type workloadCommand func(ctx context.Context, command string, read func(io.Reader) error) error

func (sm *Module) inspectLocalWorkload(ctx context.Context, args workloadProbeArgs) (*LocalWorkload, error) {
	if err := checkWorkloadTenant(ctx, args.TenantUUID); err != nil {
		return nil, err
	}
	var result *LocalWorkload
	err := sm.ssh.ExecuteWith(ctx, args.Host, sm.GetClusterID(), func(client *ssh.Client) error {
		result = inspectLocal(ctx, args.Hostname, streamWorkloadCommand(client))
		return nil
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, workloadConnectionError(err)
	}
	return result, nil
}

// Temporal records the cause chain. Preserve SSH timeouts by type
// without including the raw dial error in the activity failure.
func workloadConnectionError(err error) error {
	netErr, ok := errors.AsType[net.Error](err)
	if errors.Is(err, context.DeadlineExceeded) || ok && netErr.Timeout() {
		return temporal.NewApplicationError("workload probe SSH connection timed out", workloadSSHTimeoutType)
	}
	return errors.New("workload probe SSH connection failed")
}

// A full inventory can be large. Consume stdout while the command runs and
// require a successful exit even when it printed a complete-looking response.
func streamWorkloadCommand(client *ssh.Client) workloadCommand {
	return func(ctx context.Context, command string, read func(io.Reader) error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Each probe owns its connection exclusively. Closing it also
		// interrupts a blocked NewSession or Start before a pipe is available.
		stop := context.AfterFunc(ctx, func() { client.Close() })
		defer stop()
		session, err := client.NewSession()
		if err != nil {
			return err
		}
		defer session.Close()
		stdout, err := session.StdoutPipe()
		if err != nil {
			return err
		}
		if err = session.Start(command); err != nil {
			return err
		}
		if err = read(stdout); err != nil {
			return err
		}
		err = session.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
}
