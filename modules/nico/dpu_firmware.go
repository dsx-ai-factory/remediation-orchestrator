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
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

const (
	dpuReprovisionSet   = "Set"
	dpuReprovisionClear = "Clear"
)

// DpuReprovisionArgs carries one explicit DPU reprovision request.
type DpuReprovisionArgs struct {
	DataHall    string `json:"data_hall"`
	IncidentKey string `json:"incident_key,omitempty"`
	DpuTargetRequest
	Mode string `json:"mode"`
}

// DpuReprovisionResult reports that NICo accepted a request, not that the
// reprovisioning and firmware verification have finished. Its submission window
// and workflow/incident identity bind recovery to this accepted Set operation.
type DpuReprovisionResult struct {
	Cluster       string    `json:"cluster"`
	HostMachineID string    `json:"host_machine_id"`
	DpuMachineID  string    `json:"dpu_machine_id"`
	Mode          string    `json:"mode"`
	SiteID        string    `json:"site_id"`
	IncidentKey   string    `json:"incident_key"`
	WorkflowID    string    `json:"workflow_id"`
	RunID         string    `json:"run_id"`
	SubmittedAt   time.Time `json:"submitted_at"`
	AcceptedAt    time.Time `json:"accepted_at"`
}

// Attrs exposes the accepted request to Starlark without implying that NICo
// has finished reprovisioning or verified the firmware baseline.
func (r *DpuReprovisionResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"cluster":         scriptrt.MakeStarValue("Source data hall", r.Cluster),
		"host_machine_id": scriptrt.MakeStarValue("Verified host machine ID", r.HostMachineID),
		"dpu_machine_id":  scriptrt.MakeStarValue("DPU machine ID verified against the host; the request affects all attached DPUs", r.DpuMachineID),
		"mode":            scriptrt.MakeStarValue("Accepted request mode", r.Mode),
	}
}

// RequestDpuReprovision sets or clears reprovision requests for all DPUs on a
// host. The REST endpoint resolves its URL ID from host inventory before proxying
// to Core, even though Core also accepts individual DPU IDs for Set and Clear.
// Set requires HostUpdateInProgress with PreventAllocations on the host first.
func (c *client) RequestDpuReprovision(ctx context.Context, hostMachineID, mode string, acknowledgeAttachedInstance bool) error {
	if hostMachineID == "" {
		return fmt.Errorf("host_machine_id is required")
	}
	if mode != dpuReprovisionSet && mode != dpuReprovisionClear {
		return fmt.Errorf("unsupported DPU reprovision mode %q", mode)
	}
	request := DpuReprovisionRequest{
		Mode:                        mode,
		AcknowledgeAttachedInstance: acknowledgeAttachedInstance,
	}
	return c.doJSON(ctx, http.MethodPatch,
		"nico/machine/"+url.PathEscape(hostMachineID)+"/dpu/reprovision",
		nil, request, nil, http.StatusAccepted)
}

// DpuReprovisionActivity verifies the host-DPU relationship before submitting
// a potentially disruptive request; NICo acceptance is not completion.
func (a *activities) DpuReprovisionActivity(ctx context.Context, args DpuReprovisionArgs) (result *DpuReprovisionResult, returnErr error) {
	outcome, stage := "rejected", "preflight"
	defer func() {
		a.recordDpuReprovision(ctx, args.Mode, outcome, stage)
		auditDpuAction(ctx, args.DataHall, args.IncidentKey, "reprovision_"+strings.ToLower(dpuReprovisionModeLabel(args.Mode)), outcome, stage, args.DpuTargetRequest, returnErr)
	}()
	if args.Mode != dpuReprovisionSet && args.Mode != dpuReprovisionClear {
		return nil, nonRetryableNICoError(fmt.Errorf("Set or Clear reprovision mode is required"))
	}
	outcome, stage = "configuration_failure", "configuration"
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	outcome, stage = "preflight_failure", "preflight"
	target, err := a.validateDpuTarget(ctx, client, args.DpuTargetRequest)
	if err != nil {
		outcome = dpuPreflightOutcome(err)
		return nil, err
	}
	stage = "submission"
	args.SiteID = target.Host.SiteID
	submittedAt := time.Now().UTC()
	if err := client.RequestDpuReprovision(ctx, args.HostMachineID, args.Mode, args.AcknowledgeAttachedInstance); err != nil {
		outcome = dpuReprovisionFailureOutcome(err)
		activity.GetLogger(ctx).Info("nico.dpu_reprovision: error",
			"cluster", entry.cluster, "host_machine_id", args.HostMachineID, "dpu_machine_id", args.DpuMachineID, "mode", args.Mode, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	outcome = "accepted"
	acceptedAt := time.Now().UTC()
	activity.GetLogger(ctx).Info("nico.dpu_reprovision: accepted",
		"cluster", entry.cluster, "host_machine_id", args.HostMachineID, "dpu_machine_id", args.DpuMachineID, "mode", args.Mode)
	return &DpuReprovisionResult{Cluster: entry.cluster, HostMachineID: args.HostMachineID, DpuMachineID: args.DpuMachineID, Mode: args.Mode, SiteID: target.Host.SiteID, SubmittedAt: submittedAt, AcceptedAt: acceptedAt}, nil
}

func (m *Module) registerDpuFirmwareActivities(w worker.Worker, moduleName string) {
	// NICo may accept the PATCH before the worker records completion. Retrying
	// Set would overwrite the pending request and reset tenant approval.
	m.dpuReprovisionActFn = temporalutil.RegisterActivity(
		w, moduleName, "dpu_reprovision",
		m.activities.DpuReprovisionActivity, temporalutil.DefaultFastTimeout,
		temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{MaximumAttempts: 1}),
	)
}

func (m *Module) addDpuFirmwareBindings(dict scriptrt.StarDict) {
	dict["dpu_reprovision_set"] = scriptrt.MakeStarFn(
		"Queue reprovisioning for all DPUs attached to the verified host against NICo's configured firmware baseline. This returns after NICo accepts the request, not after firmware converges. First call nico.health_override_add(data_hall, host_machine_id, \"host-update\") so the host has HostUpdateInProgress with PreventAllocations. For an assigned host, obtain approval for disruption across all attached DPUs before setting acknowledge_attached_instance=True, and hold the host-update override throughout. Expected Instance and Tenant IDs are preflight checks; the REST PATCH does not enforce them atomically. Automated assigned-host execution remains blocked on atomic ownership validation and a delegated owning-Tenant update path.\n\n"+
			"Unassigned host example:\n"+
			"nico.health_override_add('hall', 'host-id', 'host-update')\n"+
			"result = nico.dpu_reprovision_set('hall', 'host-id', 'dpu-id')\n\n"+
			"Assigned-host acknowledgement example, for a separately authorized operation with the host-update override held and current Instance and Tenant IDs read:\n"+
			"nico.health_override_add('hall', 'host-id', 'host-update')\n"+
			"result = nico.dpu_reprovision_set('hall', 'host-id', 'dpu-id', expected_instance_id='instance-id', expected_tenant_id='tenant-id', acknowledge_attached_instance=True)",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "host_machine_id", Doc: "Verified NICo host machine ID; the REST request affects all attached DPUs."},
			{Name: "dpu_machine_id", Doc: "Expected NICo DPU machine ID used to verify the host relationship; it does not limit the request to one DPU."},
			{Name: "site_id", Doc: "Expected NICo site UUID; omit to use the host record's site.", Optional: true, Default: ""},
			{Name: "expected_instance_id", Doc: "Current attached Instance ID checked before submission, required for an assigned host; not enforced atomically by PATCH.", Optional: true, Default: ""},
			{Name: "expected_tenant_id", Doc: "Current owning Tenant ID checked before submission, required for an assigned host; not enforced atomically by PATCH.", Optional: true, Default: ""},
			{Name: "acknowledge_attached_instance", Doc: "Explicitly acknowledge disruption of the attached Instance across all host DPUs; defaults to false.", Optional: true, Default: false},
			{Name: "incident_key", Doc: "Stable incident key required when this receipt will be used for firmware recovery.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "result", Doc: "DpuReprovisionResult for the accepted Set request."}},
		func(ctx workflow.Context, dataHall, hostMachineID, dpuMachineID, siteID, expectedInstanceID, expectedTenantID string, acknowledgeAttachedInstance bool, incidentKey string) (*DpuReprovisionResult, error) {
			return m.requestDpuReprovision(ctx, dataHall, DpuTargetRequest{
				HostMachineID: hostMachineID, DpuMachineID: dpuMachineID, SiteID: siteID,
				ExpectedInstanceID: expectedInstanceID, ExpectedTenantID: expectedTenantID, AcknowledgeAttachedInstance: acknowledgeAttachedInstance,
			}, dpuReprovisionSet, incidentKey)
		},
	)
	dict["dpu_reprovision_clear"] = scriptrt.MakeStarFn(
		"Remove pending reprovisioning requests for all DPUs attached to the verified host. Clear does not reverse an update already in progress. Remove the host-update health override only after verifying the host is safe to allocate again. Assigned-host acknowledgement covers all attached DPUs; hold the override throughout. Expected Instance and Tenant IDs are preflight checks, not an atomic PATCH condition. Automated assigned-host execution remains blocked on atomic ownership validation and the delegated owning-Tenant update path.\n\n"+
			"Unassigned host example:\n"+
			"result = nico.dpu_reprovision_clear('hall', 'host-id', 'dpu-id')\n\n"+
			"Assigned-host acknowledgement example, for a separately authorized operation with the host-update override held and current Instance and Tenant IDs read:\n"+
			"result = nico.dpu_reprovision_clear('hall', 'host-id', 'dpu-id', expected_instance_id='instance-id', expected_tenant_id='tenant-id', acknowledge_attached_instance=True)",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "host_machine_id", Doc: "Verified NICo host machine ID; the REST request affects all attached DPUs."},
			{Name: "dpu_machine_id", Doc: "Expected NICo DPU machine ID used to verify the host relationship; it does not limit the request to one DPU."},
			{Name: "site_id", Doc: "Expected NICo site UUID; omit to use the host record's site.", Optional: true, Default: ""},
			{Name: "expected_instance_id", Doc: "Current attached Instance ID checked before submission, required for an assigned host; not enforced atomically by PATCH.", Optional: true, Default: ""},
			{Name: "expected_tenant_id", Doc: "Current owning Tenant ID checked before submission, required for an assigned host; not enforced atomically by PATCH.", Optional: true, Default: ""},
			{Name: "acknowledge_attached_instance", Doc: "Explicitly acknowledge the attached Instance across all host DPUs; defaults to false.", Optional: true, Default: false},
		},
		[]scriptrt.Return{{Name: "result", Doc: "DpuReprovisionResult for the accepted Clear request."}},
		func(ctx workflow.Context, dataHall, hostMachineID, dpuMachineID, siteID, expectedInstanceID, expectedTenantID string, acknowledgeAttachedInstance bool) (*DpuReprovisionResult, error) {
			return m.requestDpuReprovision(ctx, dataHall, DpuTargetRequest{
				HostMachineID: hostMachineID, DpuMachineID: dpuMachineID, SiteID: siteID,
				ExpectedInstanceID: expectedInstanceID, ExpectedTenantID: expectedTenantID, AcknowledgeAttachedInstance: acknowledgeAttachedInstance,
			}, dpuReprovisionClear, "")
		},
	)
}

func (m *Module) requestDpuReprovision(ctx workflow.Context, dataHall string, target DpuTargetRequest, mode, incidentKey string) (*DpuReprovisionResult, error) {
	dataHall, err := m.routeDataHall(ctx, dataHall)
	if err != nil {
		return nil, err
	}
	result, err := m.dpuReprovisionActFn(ctx, DpuReprovisionArgs{
		DataHall: dataHall, IncidentKey: incidentKey, DpuTargetRequest: target, Mode: mode,
	}).Get(ctx)
	if err != nil {
		temporalutil.EscalateIncident(ctx, err)
		return nil, fmt.Errorf("dpu reprovision %s activity failed: %w", mode, err)
	}
	info := workflow.GetInfo(ctx)
	result.IncidentKey = incidentKey
	result.WorkflowID = info.WorkflowExecution.ID
	result.RunID = info.WorkflowExecution.RunID
	return result, nil
}
