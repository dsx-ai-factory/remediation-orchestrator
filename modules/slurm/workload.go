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

const workloadProbeBudget = 2 * time.Minute

type workloadProbeArgs struct {
	Host       string    `json:"host"`
	TenantUUID uuid.UUID `json:"tenant_uuid"`
	Hostname   string    `json:"hostname"`
}

func (sm *Module) registerWorkloadActivity(w worker.Worker) {
	timeout := temporalutil.Timeout{StartToClose: workloadProbeBudget, ScheduleToClose: workloadProbeBudget}
	sm.inspectLocalFn = temporalutil.RegisterActivity(w, "slurm", "inspect_local_workload",
		sm.inspectLocalWorkload, timeout, temporalutil.WithActivityMaximumAttempts(1))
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

// InspectLocalWorkload checks one compute node's Slurm step cgroups over SSH.
// An empty tree does not rule out an allocation or processes outside the tree.
func (sm *Module) InspectLocalWorkload(parent workflow.Context, hostname string) (*LocalWorkload, error) {
	if !validResolveIdentifier.MatchString(hostname) || strings.EqualFold(hostname, "localhost") {
		return nil, errors.New("expected one literal Slurm hostname other than localhost")
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	id, err := workloadTenant(parent)
	if err != nil {
		return nil, err
	}

	// Registry and transport lookups must share the probe's budget.
	ctx, cancel := workflow.WithCancel(parent)
	defer cancel()
	deadline := workflow.Now(ctx).Add(workloadProbeBudget)
	timer := workflow.NewTimer(ctx, workloadProbeBudget)
	workflow.Go(ctx, func(ctx workflow.Context) {
		if timer.Get(ctx, nil) == nil {
			cancel()
		}
	})
	result, err := sm.localWorkload(ctx, id, hostname, deadline)
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	// A completed activity can prove work even if the workflow resumes late.
	if err == nil && result != nil && result.Status == workloadBusy {
		return result, nil
	}
	if ctx.Err() != nil || !workflow.Now(ctx).Before(deadline) {
		err = context.DeadlineExceeded
	}
	if err != nil || result == nil {
		return unknownLocalWorkload(workloadFailure(err, "local_probe_failed")), nil
	}
	return result, nil
}

// Early failures skip stepDetails.finish, but JSON callers still expect an array.
func unknownLocalWorkload(reason string) *LocalWorkload {
	return &LocalWorkload{Status: workloadUnknown, Reason: reason, Steps: []*WorkloadStep{}}
}

func (sm *Module) localWorkload(ctx workflow.Context, id uuid.UUID, hostname string, deadline time.Time) (*LocalWorkload, error) {
	nodes, err := sm.noderegistry.ListNodesWithFilters(ctx, noderegistry.ListNodesWithFiltersArgs{
		ExactHostnamesFilter: []string{hostname}, SyncStatus: noderegistry.SyncStatusCurrent,
		Page: 1, PageSize: 2,
	})
	// Count and page can see different snapshots. Neither alone proves uniqueness.
	if err != nil || nodes == nil || nodes.Total != 1 || len(nodes.Nodes) != 1 ||
		!currentWorkloadHost(nodes.Nodes[0], id) || nodes.Nodes[0].Hostname != hostname {
		return unknownLocalWorkload("target_identity_unverified"), nil
	}
	host, err := sm.resolveWorkloadHost(ctx, nodes.Nodes[0])
	if err != nil {
		return unknownLocalWorkload("target_address_unavailable"), nil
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
	// Passing the ID would fetch another row whose hostname we haven't verified.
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
	if app, ok := errors.AsType[*temporal.ApplicationError](err); ok && app.Type() == workloadSSHTimeoutType {
		return "timeout"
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

// Stream step rows so a long listing does not have to fit in memory. A
// complete-looking response can still be followed by a failed exit.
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
