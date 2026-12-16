// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	temporal_enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// ClaimNodeWorkflowName is the registered Temporal workflow type for one
// machine's claim.
const ClaimNodeWorkflowName = "screentest_claim_node"

// claimWorkflowIDPrefix plus the machine ID is the claim's workflow ID. While
// a claim for a machine is running, Temporal refuses a second start with the
// same ID, and the bulk binding reports that machine as failed.
const claimWorkflowIDPrefix = "screentest-claim-"

// claimInstanceNamePrefix names claim instances apart from break-fix repair
// instances ("maestro-repair-") in NICo.
const claimInstanceNamePrefix = "maestro-screening-"

const (
	claimInstanceReadyPollInterval = 30 * time.Second
	// claimInstanceReadyInactivityTimeout bounds how long the claim waits with
	// no observable instance progress. Provisioning installs an OS image, so
	// the bound is on stalling, not total duration, mirroring the
	// tenant-operations VPC wait in the nico module.
	claimInstanceReadyInactivityTimeout = 30 * time.Minute
)

// claimInstanceIPFamilies is the address family NICo picks a prefix for when
// it attaches the claim instance to the VPC.
var claimInstanceIPFamilies = []string{"IPv4"}

// ClaimNodeWorkflowArgs claims one NICo machine for screening: an instance in
// the given VPC that boots the screening OS, labeled so the claimed-node
// listing picks it up. NICo picks the network inside the VPC.
type ClaimNodeWorkflowArgs struct {
	DataHall  string `json:"data_hall"`
	MachineID string `json:"machine_id"`
	VPCID     string `json:"vpc_id"`
}

func (a ClaimNodeWorkflowArgs) validate() error {
	if a.DataHall == "" {
		return fmt.Errorf("data_hall is required")
	}
	if a.MachineID == "" {
		return fmt.Errorf("machine_id is required")
	}
	if a.VPCID == "" {
		return fmt.Errorf("vpc_id is required")
	}
	return nil
}

// ClaimNodeWorkflowResult reports the claimed instance. Hostname is absent on
// purpose: the pipeline resolves hostnames from the node registry.
type ClaimNodeWorkflowResult struct {
	MachineID  string `json:"machine_id"`
	InstanceID string `json:"instance_id"`
	// ClaimID is the screening claim label read back from the instance.
	ClaimID   string `json:"claim_id"`
	OverlayIP string `json:"overlay_ip,omitempty"`
	Status    string `json:"status"`
	DataHall  string `json:"data_hall"`
}

// ClaimNodeWorkflow provisions one machine for screening. Steps: read the
// VPC (its TenantID is the NICo tenant, which lives in no config), resolve the
// current screening OS, create the labeled instance, and wait for it to reach
// Ready. On a failed wait the instance is left in place for the operator; the
// release contract is not wired yet, so nothing can safely hand the claim back.
func (m *Module) ClaimNodeWorkflow(ctx workflow.Context, args ClaimNodeWorkflowArgs) (*ClaimNodeWorkflowResult, error) {
	if err := args.validate(); err != nil {
		return nil, err
	}
	if m.nicoProvider == nil {
		return nil, fmt.Errorf("claiming nodes requires the nico module, which is not loaded in this deployment")
	}

	vpcResult, err := m.nicoProvider.GetVPC(ctx, nico.GetVPCArgs{VPCID: args.VPCID, DataHall: args.DataHall})
	if err != nil {
		return nil, err
	}
	if !vpcResult.Success || vpcResult.VPC == nil {
		return nil, fmt.Errorf("get VPC %q in data hall %q: %s", args.VPCID, args.DataHall, vpcResult.Error)
	}
	if vpcResult.VPC.TenantID == "" {
		return nil, fmt.Errorf("VPC %q carries no tenant ID; cannot target the create", vpcResult.VPC.ID)
	}

	operatingSystem, err := m.nicoProvider.ResolveScreeningOperatingSystem(ctx, args.DataHall)
	if err != nil {
		return nil, err
	}

	newClaimID, err := mintClaimID(ctx)
	if err != nil {
		return nil, err
	}
	createResult, err := m.nicoProvider.CreateRepairInstance(ctx, nico.CreateRepairInstanceArgs{
		MachineID:         args.MachineID,
		TenantID:          vpcResult.VPC.TenantID,
		VPCID:             vpcResult.VPC.ID,
		Name:              claimInstanceNamePrefix + args.MachineID,
		OperatingSystemID: operatingSystem.ID,
		IPFamilies:        claimInstanceIPFamilies,
		Labels:            map[string]string{ClaimLabelScreeningClaimID: newClaimID},
		DataHall:          args.DataHall,
	})
	if err != nil {
		return nil, err
	}
	if !createResult.Success || createResult.Instance == nil {
		return nil, fmt.Errorf("create screening instance on machine %q: %s", args.MachineID, createResult.Error)
	}

	// The create reuses an instance an earlier run made for this machine, so
	// the claim ID is read from the instance, not taken from this run.
	claimID := createResult.Instance.Labels[ClaimLabelScreeningClaimID]
	if claimID == "" {
		return nil, fmt.Errorf("instance %q on machine %q has no %s label; it was not created by a screening claim",
			createResult.Instance.ID, args.MachineID, ClaimLabelScreeningClaimID)
	}

	instance, err := m.waitForClaimInstanceReady(ctx, args.DataHall, createResult.Instance)
	if err != nil {
		return nil, err
	}

	result := &ClaimNodeWorkflowResult{
		MachineID:  args.MachineID,
		InstanceID: instance.ID,
		ClaimID:    claimID,
		Status:     instance.Status,
		DataHall:   args.DataHall,
	}
	if overlayIP := instanceOverlayIP(instance); overlayIP.IsValid() {
		result.OverlayIP = overlayIP.String()
	}
	return result, nil
}

// waitForClaimInstanceReady polls the instance until Ready, failing on the
// terminal Error status or when no observable progress happens for the
// inactivity timeout. Progress is a status change, the same rule the nico
// module's VPC readiness wait uses. The timeout covers both the sleep and the
// status read, so a slow read cannot push the stall report past the deadline.
func (m *Module) waitForClaimInstanceReady(ctx workflow.Context, dataHall string, instance *nico.Instance) (*nico.Instance, error) {
	current := instance
	deadline := workflow.Now(ctx).Add(claimInstanceReadyInactivityTimeout)
	for {
		if current == nil || current.ID == "" {
			return nil, fmt.Errorf("instance lookup returned an empty instance")
		}
		switch current.Status {
		case nico.InstanceStatusReady:
			return current, nil
		case nico.InstanceStatusError:
			return nil, fmt.Errorf("instance %q entered status Error while provisioning; it is left in place for the operator", current.ID)
		}
		stalled := fmt.Errorf("instance %q made no observable progress for %s (last status %q); it is left in place for the operator",
			current.ID, claimInstanceReadyInactivityTimeout, current.Status)
		remaining := deadline.Sub(workflow.Now(ctx))
		if remaining <= 0 {
			return nil, stalled
		}
		if err := workflow.Sleep(ctx, min(claimInstanceReadyPollInterval, remaining)); err != nil {
			return nil, fmt.Errorf("wait to poll instance %q: %w", current.ID, err)
		}
		remaining = deadline.Sub(workflow.Now(ctx))
		if remaining <= 0 {
			return nil, stalled
		}
		lookup, expired, err := m.getClaimInstanceWithin(ctx, dataHall, current.ID, remaining)
		if expired {
			return nil, stalled
		}
		if err != nil {
			return nil, err
		}
		if !lookup.Success || lookup.Instance == nil {
			return nil, fmt.Errorf("get instance %q: %s", current.ID, lookup.Error)
		}
		if lookup.Instance.Status != current.Status {
			deadline = workflow.Now(ctx).Add(claimInstanceReadyInactivityTimeout)
		}
		current = lookup.Instance
	}
}

// getClaimInstanceWithin reads the instance, but gives up when the read takes
// longer than the limit. It reports expired=true in that case and cancels the
// pending read.
func (m *Module) getClaimInstanceWithin(ctx workflow.Context, dataHall, instanceID string, limit time.Duration) (*nico.GetInstanceResult, bool, error) {
	readCtx, cancel := workflow.WithCancel(ctx)
	defer cancel()

	var lookup *nico.GetInstanceResult
	var readErr error
	read, settleRead := workflow.NewFuture(ctx)
	workflow.Go(readCtx, func(goCtx workflow.Context) {
		result, err := m.nicoProvider.GetInstance(goCtx, nico.GetInstanceArgs{InstanceID: instanceID, DataHall: dataHall})
		lookup, readErr = result, err
		settleRead.Set(nil, nil)
	})

	expired := false
	selector := workflow.NewSelector(ctx)
	selector.AddFuture(read, func(workflow.Future) {})
	selector.AddFuture(workflow.NewTimer(readCtx, limit), func(workflow.Future) { expired = true })
	selector.Select(ctx)
	if expired {
		return nil, true, nil
	}
	return lookup, false, readErr
}

// ClaimNodeOutcome is one machine's row in the bulk claim result.
type ClaimNodeOutcome struct {
	MachineID  string `json:"machine_id"`
	WorkflowID string `json:"workflow_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	ClaimID    string `json:"claim_id,omitempty"`
	OverlayIP  string `json:"overlay_ip,omitempty"`
	// Status is "claimed" (Ready, wait=True), "launched" (started, wait=False)
	// or "failed".
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

func (o *ClaimNodeOutcome) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"machine_id":  scriptrt.MakeStarValue("NICo machine ID", o.MachineID),
		"workflow_id": scriptrt.MakeStarValue("Claim workflow ID (deterministic per machine)", o.WorkflowID),
		"run_id":      scriptrt.MakeStarValue("Claim workflow run ID", o.RunID),
		"instance_id": scriptrt.MakeStarValue("Claimed NICo instance ID (set once Ready)", o.InstanceID),
		"claim_id":    scriptrt.MakeStarValue("Screening claim ID on the instance (set once Ready)", o.ClaimID),
		"overlay_ip":  scriptrt.MakeStarValue("Overlay IP the machine is reachable on while claimed", o.OverlayIP),
		"status":      scriptrt.MakeStarValue("claimed, launched, or failed", o.Status),
		"error":       scriptrt.MakeStarValue("Failure reason when status is failed", o.Error),
	}
}

// ClaimNodesResult is the bulk claim outcome: fail-forward, one row per
// machine, successes stand while failures carry their reason.
type ClaimNodesResult struct {
	Nodes     []*ClaimNodeOutcome `json:"nodes"`
	Succeeded int                 `json:"succeeded"`
	Failed    int                 `json:"failed"`
}

func (r *ClaimNodesResult) Attrs() scriptrt.StarDict {
	nodes := make([]interface{}, len(r.Nodes))
	for i := range r.Nodes {
		nodes[i] = r.Nodes[i]
	}
	return scriptrt.StarDict{
		"nodes":     scriptrt.MakeStarValue("Per-machine claim outcomes, in input order", nodes),
		"succeeded": scriptrt.MakeStarValue("Machines claimed (or launched when wait=False)", r.Succeeded),
		"failed":    scriptrt.MakeStarValue("Machines whose claim failed", r.Failed),
	}
}

// claimChildFuture pairs a dispatched claim child with the machine it claims
// so the FIFO drain can bucket the result.
type claimChildFuture struct {
	outcome *ClaimNodeOutcome
	future  workflow.ChildWorkflowFuture
}

// claimNodes launches one ClaimNodeWorkflow child per machine ID with bounded
// FIFO concurrency, deterministic per-machine workflow IDs, and fail-forward
// per-machine outcomes. It finds the data hall from the VPC, so the caller
// does not pass one.
func (m *Module) claimNodes(ctx workflow.Context, machineIDs []string, vpcID string, wait bool) (*ClaimNodesResult, error) {
	if m.nicoProvider == nil {
		return nil, fmt.Errorf("claim_nodes requires the nico module, which is not loaded in this deployment")
	}
	if len(machineIDs) == 0 {
		return nil, fmt.Errorf("machine_ids must not be empty")
	}
	if len(slices.Compact(slices.Sorted(slices.Values(machineIDs)))) != len(machineIDs) {
		return nil, fmt.Errorf("machine_ids must not contain duplicates")
	}
	if vpcID == "" {
		return nil, fmt.Errorf("vpc_id is required")
	}

	dataHall, err := m.claimDataHall(ctx, vpcID)
	if err != nil {
		return nil, err
	}

	// Children outlive the launching REPL cell when not awaited: the script
	// runner cancels its execution context during normal cleanup, which would
	// reach a child before PARENT_CLOSE_POLICY_ABANDON matters.
	childParentCtx := ctx
	if !wait {
		childParentCtx, _ = workflow.NewDisconnectedContext(ctx)
	}

	result := &ClaimNodesResult{Nodes: make([]*ClaimNodeOutcome, 0, len(machineIDs))}
	maxParallel := resolveFanOutConcurrency(0, len(machineIDs))
	inFlight := make([]claimChildFuture, 0, maxParallel)

	drainOne := func() {
		cf := inFlight[0]
		inFlight = inFlight[1:]
		var childResult ClaimNodeWorkflowResult
		if err := cf.future.Get(ctx, &childResult); err != nil {
			cf.outcome.Status = "failed"
			cf.outcome.Error = err.Error()
			return
		}
		cf.outcome.Status = "claimed"
		cf.outcome.InstanceID = childResult.InstanceID
		cf.outcome.ClaimID = childResult.ClaimID
		cf.outcome.OverlayIP = childResult.OverlayIP
	}

	for _, machineID := range machineIDs {
		outcome := &ClaimNodeOutcome{MachineID: machineID, Status: "launched"}
		result.Nodes = append(result.Nodes, outcome)

		future, err := m.tenantWorkflowExecutor.ExecuteChild(childParentCtx, workflowexec.TenantChildRequest{
			ID: workflowexec.LogicalID(claimWorkflowIDPrefix + machineID),
			Options: workflow.ChildWorkflowOptions{
				TaskQueue:         m.Worker.TaskQueue(),
				ParentClosePolicy: temporal_enums.PARENT_CLOSE_POLICY_ABANDON,
			},
		}, ClaimNodeWorkflowName, ClaimNodeWorkflowArgs{
			DataHall:  dataHall,
			MachineID: machineID,
			VPCID:     vpcID,
		})
		if err != nil {
			outcome.Status = "failed"
			outcome.Error = err.Error()
			continue
		}
		var execution workflow.Execution
		if err := future.GetChildWorkflowExecution().Get(childParentCtx, &execution); err != nil {
			outcome.Status = "failed"
			outcome.Error = err.Error()
			continue
		}
		outcome.WorkflowID = execution.ID
		outcome.RunID = execution.RunID
		if !wait {
			continue
		}
		inFlight = append(inFlight, claimChildFuture{outcome: outcome, future: future})
		if len(inFlight) >= maxParallel {
			drainOne()
		}
	}
	for len(inFlight) > 0 {
		drainOne()
	}

	for _, outcome := range result.Nodes {
		if outcome.Status == "failed" {
			result.Failed++
		} else {
			result.Succeeded++
		}
	}
	return result, nil
}

// claimDataHall finds the data hall whose NICo holds the VPC. It asks each
// configured hall in config order and returns the first hall that has it.
func (m *Module) claimDataHall(ctx workflow.Context, vpcID string) (string, error) {
	var halls []string
	if err := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		var names []string
		for _, hall := range m.nicoProvider.DataHallContexts() {
			if hall.RESTEnabled {
				names = append(names, hall.Name)
			}
		}
		return names
	}).Get(&halls); err != nil {
		return "", fmt.Errorf("decode the configured data halls: %w", err)
	}
	if len(halls) == 0 {
		return "", fmt.Errorf("the nico module has no data hall with the REST API enabled")
	}
	var misses []string
	for _, hall := range halls {
		lookup, err := m.nicoProvider.GetVPC(ctx, nico.GetVPCArgs{VPCID: vpcID, DataHall: hall})
		if err != nil {
			return "", err
		}
		if lookup.Success && lookup.VPC != nil {
			return hall, nil
		}
		misses = append(misses, fmt.Sprintf("%s: %s", hall, lookup.Error))
	}
	return "", fmt.Errorf("no configured data hall has VPC %q (%s)", vpcID, strings.Join(misses, "; "))
}

// mintClaimID makes a new claim ID through a side effect so a replay keeps
// the recorded value.
func mintClaimID(ctx workflow.Context) (string, error) {
	var claimID string
	encoded := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		return uuid.NewString()
	})
	if err := encoded.Get(&claimID); err != nil {
		return "", fmt.Errorf("decode claim id: %w", err)
	}
	return claimID, nil
}

// addClaimBindings adds the screentest.claim_nodes binding.
func (m *Module) addClaimBindings(dict scriptrt.StarDict) {
	dict["claim_nodes"] = scriptrt.MakeStarFn(
		"Claim NICo machines for screening: one screentest_claim_node workflow per machine ID, "+
			"each creating an instance on that machine in the given VPC, booting the current "+
			"screening OS, and labeling it so screentest.list_claimed_nodes returns the node once "+
			"the node registry has it. The call finds the data hall that holds the VPC and lets "+
			"NICo pick the network inside the VPC. Listing claimed nodes also requires "+
			"claim_scoped_selection_enabled in the screentest module config. Workflow IDs are "+
			"deterministic (screentest-claim-<machine_id>), so a second call for a machine whose "+
			"claim is still running does not start another claim and reports that machine as "+
			"failed. Fail-forward: per-machine failures come back in the result while successes "+
			"stand, with no rollback. "+
			"Example: r = screentest.claim_nodes([\"fm100...\"], \"<vpc-id>\")",
		[]scriptrt.Param{
			{Name: "machine_ids", Doc: "NICo machine IDs to claim; a machine may appear only once."},
			{Name: "vpc_id", Doc: "NICo VPC the instances are created in."},
			{Name: "wait", Doc: "Wait for every instance to reach Ready. False returns after launch with workflow IDs; the claims keep running detached.", Optional: true, Default: true},
		},
		[]scriptrt.Return{{Name: "result", Doc: "ClaimNodesResult with per-machine outcomes and counts."}},
		m.claimNodes,
	)
}
