// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"fmt"
	"strings"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// DpuPowerArgs selects one previously verified DPU remediation target.
type DpuPowerArgs struct {
	DataHall    string `json:"data_hall"`
	IncidentKey string `json:"incident_key,omitempty"`
	DpuTargetRequest
}

// DpuPowerResult reports NICo's acceptance of a DPU restart. It does not
// report completion; workflows must observe the DPU returning to service.
type DpuPowerResult struct {
	Accepted     bool   `json:"accepted"`
	Cluster      string `json:"cluster"`
	DpuMachineID string `json:"dpu_machine_id"`
	SiteID       string `json:"site_id"`
	Action       string `json:"action"`
}

// Attrs exposes the accepted request to Starlark.
func (r *DpuPowerResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"accepted":       scriptrt.MakeStarValue("Whether NICo accepted the restart", r.Accepted),
		"cluster":        scriptrt.MakeStarValue("Target data hall", r.Cluster),
		"dpu_machine_id": scriptrt.MakeStarValue("NICo DPU machine ID", r.DpuMachineID),
		"site_id":        scriptrt.MakeStarValue("NICo site ID", r.SiteID),
		"action":         scriptrt.MakeStarValue("Accepted DPU power action", r.Action),
	}
}

// validateDpuPowerTarget uses the same site-bound connection for validation and
// dispatch. The existing power RPC cannot condition a restart on an Instance,
// so any attached or ambiguous target is refused.
func (a *adminClient) validateDpuPowerTarget(ctx context.Context, siteID string, req DpuTargetRequest) error {
	if strings.TrimSpace(req.HostMachineID) == "" || strings.TrimSpace(req.DpuMachineID) == "" {
		return dpuSafetyError("host_machine_id and dpu_machine_id are required")
	}
	if strings.TrimSpace(siteID) == "" || (req.SiteID != "" && req.SiteID != siteID) {
		return dpuSafetyError("requested site must match the configured NICo site")
	}
	if err := a.init(); err != nil {
		return err
	}
	machines, err := a.forge.FindMachinesByIds(ctx, &nicopb.MachinesByIdsRequest{MachineIds: []*nicopb.MachineId{{Id: req.HostMachineID}, {Id: req.DpuMachineID}}})
	if err != nil {
		return fmt.Errorf("read host and DPU machines: %w", err)
	}
	var host, dpu *nicopb.Machine
	for _, machine := range machines.GetMachines() {
		switch machine.GetId().GetId() {
		case req.HostMachineID:
			if host != nil {
				return dpuSafetyError("NICo returned an ambiguous host identity")
			}
			host = machine
		case req.DpuMachineID:
			if dpu != nil {
				return dpuSafetyError("NICo returned an ambiguous DPU identity")
			}
			dpu = machine
		}
	}
	if host == nil || host.GetMachineType() != nicopb.MachineType_HOST || dpu == nil || dpu.GetMachineType() != nicopb.MachineType_DPU {
		return dpuSafetyError("NICo host or DPU identity is missing or mismatched")
	}
	statusHostID := dpu.GetStatus().GetAssociatedHostMachineId().GetId()
	topHostID := dpu.GetAssociatedHostMachineId().GetId()
	if (statusHostID == "" && topHostID == "") || (statusHostID != "" && statusHostID != req.HostMachineID) || (topHostID != "" && topHostID != req.HostMachineID) {
		return dpuSafetyError("NICo DPU host relation is missing or mismatched")
	}
	instances, err := a.forge.FindInstanceByMachineID(ctx, &nicopb.MachineId{Id: req.HostMachineID})
	if err != nil {
		return fmt.Errorf("read host instance identity: %w", err)
	}
	if instances == nil || len(instances.GetInstances()) != 0 {
		return dpuSafetyError("attached or ambiguous instance targets must be escalated for operator handling")
	}
	return nil
}

func dpuPowerFailureOutcome(err error) string {
	switch status.Code(err) {
	case codes.InvalidArgument, codes.NotFound, codes.PermissionDenied, codes.Unauthenticated, codes.FailedPrecondition:
		return "rejected"
	default:
		return "ambiguous_failure"
	}
}

func (a *activities) recordDpuPower(ctx context.Context, outcome, stage string) {
	if a.metrics.dpuPowerRequests != nil {
		a.metrics.dpuPowerRequests.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome), attribute.String("stage", stage)))
	}
}

// DpuPowerActivity revalidates the target and submits one GracefulRestart.
// Automatic activity retries are disabled at registration because a failed
// response can be ambiguous after NICo dispatches the operation.
func (a *activities) DpuPowerActivity(ctx context.Context, args DpuPowerArgs) (result *DpuPowerResult, returnErr error) {
	outcome, stage := "configuration_failure", "configuration"
	defer func() {
		a.recordDpuPower(ctx, outcome, stage)
		auditDpuAction(ctx, args.DataHall, args.IncidentKey, "restart", outcome, stage, args.DpuTargetRequest, returnErr)
	}()
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	stage = "preflight"
	if !a.dpuRemediationEnabled {
		outcome = "rejected"
		return nil, dpuSafetyError("DPU remediation is disabled")
	}
	// Core's existing power RPC has no conditional instance/tenant fields.
	// Attached targets must be escalated rather than bypassing that protection.
	if args.AcknowledgeAttachedInstance || args.ExpectedInstanceID != "" || args.ExpectedTenantID != "" {
		outcome = "rejected"
		return nil, dpuSafetyError("DPU power does not support attached-instance targets; escalate for operator handling")
	}
	stage = "configuration"
	adminClient, err := entry.AdminClient()
	if err != nil {
		return nil, err
	}
	outcome, stage = "preflight_failure", "preflight"
	if err := adminClient.validateDpuPowerTarget(ctx, entry.siteID, args.DpuTargetRequest); err != nil {
		outcome = dpuPreflightOutcome(err)
		return nil, err
	}
	stage = "submission"
	args.SiteID = entry.siteID
	if err := adminClient.AdminPower(ctx, args.DpuMachineID, "GracefulRestart"); err != nil {
		outcome = dpuPowerFailureOutcome(err)
		log.Error("nico.dpu_power: request failed", "cluster", entry.cluster,
			"site_id", entry.siteID, "dpu_machine_id", args.DpuMachineID,
			"outcome", outcome, "error", err.Error())
		return nil, err
	}
	outcome = "accepted"
	log.Info("nico.dpu_power: graceful restart accepted", "cluster", entry.cluster,
		"site_id", entry.siteID, "dpu_machine_id", args.DpuMachineID)
	return &DpuPowerResult{
		Accepted: true, Cluster: entry.cluster, DpuMachineID: args.DpuMachineID,
		SiteID: entry.siteID, Action: "GracefulRestart",
	}, nil
}

func (m *Module) registerDpuPowerActivity(w worker.Worker, moduleName string) {
	// A timeout can occur after NICo dispatches the restart. Replaying the
	// activity could restart the DPU twice, so ambiguous failures are surfaced
	// to the workflow for observation and operator handling.
	m.dpuPowerActFn = temporalutil.RegisterActivity(
		w, moduleName, "dpu_power", m.activities.DpuPowerActivity, temporalutil.DefaultFastTimeout,
		temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{MaximumAttempts: 1}),
	)
}

func (m *Module) addDpuPowerBinding(dict scriptrt.StarDict) {
	dict["dpu_power"] = scriptrt.MakeStarFn(
		"Submit a guarded GracefulRestart for one DPU on an unassigned host using the existing admin gRPC power operation. Admin gRPC and a configured site are required. Attached or ambiguous targets must be escalated. Acceptance is not completion; the workflow must observe the DPU going down and returning healthy. Ambiguous failures are never retried automatically. Example: nico.dpu_power('hall', 'host-id', 'dpu-id').accepted",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "host_machine_id", Doc: "Expected NICo host machine ID."},
			{Name: "dpu_machine_id", Doc: "NICo DPU machine ID attached to that host."},
			{Name: "site_id", Doc: "Expected site UUID; omit to use the configured NICo site.", Optional: true, Default: ""},
			{Name: "incident_key", Doc: "Incident correlation key for audit records; does not grant approval or deduplicate the external action.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "result", Doc: "DpuPowerResult with .accepted, target identifiers, and .action."}},
		func(ctx workflow.Context, dataHall, hostMachineID, dpuMachineID, siteID, incidentKey string) (*DpuPowerResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.dpuPowerActFn(ctx, DpuPowerArgs{DataHall: dataHall, IncidentKey: incidentKey, DpuTargetRequest: DpuTargetRequest{
				HostMachineID: hostMachineID, DpuMachineID: dpuMachineID, SiteID: siteID,
			}}).Get(ctx)
			if err != nil {
				temporalutil.EscalateIncident(ctx, err)
				return nil, fmt.Errorf("dpu_power activity failed: %w", err)
			}
			return result, nil
		},
	)
}
