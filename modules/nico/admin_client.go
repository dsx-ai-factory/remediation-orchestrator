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
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"sort"
	"sync"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
)

// adminClient wraps a per-data-hall mTLS gRPC connection to either the local
// Agent or carbide-api's admin surface. The connection is established lazily on
// first use so the module constructor never reads files or dials the network.
// Certs are re-read on each TLS handshake so rotation is picked up without a
// restart.
type adminClient struct {
	mu      sync.Mutex
	conn    *grpc.ClientConn
	rpc     grpc.ClientConnInterface
	forge   nicopb.ForgeClient
	connect func() (*grpc.ClientConn, nicopb.ForgeClient, error)
}

func newAdminClient(cfg *resolvedAdminConfig) *adminClient {
	if !cfg.enabled() {
		return nil
	}
	return &adminClient{
		connect: makeAdminConnector(cfg),
	}
}

func newCallHomeAdminClient(dispatcher CallHomeDispatcher, siteID string) *adminClient {
	rpc := &callHomeGRPCClient{dispatcher: dispatcher, siteID: siteID}
	return &adminClient{rpc: rpc, forge: nicopb.NewForgeClient(rpc)}
}

func makeAdminConnector(cfg *resolvedAdminConfig) func() (*grpc.ClientConn, nicopb.ForgeClient, error) {
	return func() (*grpc.ClientConn, nicopb.ForgeClient, error) {
		rootPEM, err := os.ReadFile(cfg.RootCAPath)
		if err != nil {
			return nil, nil, fmt.Errorf("read admin root CA at %s: %w", cfg.RootCAPath, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(rootPEM) {
			return nil, nil, fmt.Errorf("parse admin root CA at %s", cfg.RootCAPath)
		}

		tlsCfg := &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    pool,
			ServerName: cfg.GRPCAuthority,
			GetClientCertificate: func(_ *tls.CertificateRequestInfo) (*tls.Certificate, error) {
				c, loadErr := tls.LoadX509KeyPair(cfg.ClientCertPath, cfg.ClientKeyPath)
				if loadErr != nil {
					return nil, fmt.Errorf("load admin client cert/key: %w", loadErr)
				}
				return &c, nil
			},
		}

		conn, err := grpc.NewClient(cfg.GRPCAddr,
			grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg)))
		if err != nil {
			return nil, nil, fmt.Errorf("dial admin gRPC at %s: %w", cfg.GRPCAddr, err)
		}

		return conn, nicopb.NewForgeClient(conn), nil
	}
}

func (a *adminClient) init() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.forge != nil {
		return nil
	}
	conn, forge, err := a.connect()
	if err != nil {
		return err
	}
	a.conn = conn
	a.rpc = conn
	a.forge = forge
	return nil
}

// Invoke lets generated NICo bindings use the same lazy gRPC connection as the
// hand-written admin calls.
func (a *adminClient) Invoke(ctx context.Context, method string, request, response any, opts ...grpc.CallOption) error {
	if err := a.init(); err != nil {
		return err
	}
	return a.rpc.Invoke(ctx, method, request, response, opts...)
}

// validPowerActions maps user-facing action strings to proto enum values.
var validPowerActions = map[string]nicopb.AdminPowerControlRequest_SystemPowerControl{
	"On":               nicopb.AdminPowerControlRequest_On,
	"GracefulShutdown": nicopb.AdminPowerControlRequest_GracefulShutdown,
	"ForceOff":         nicopb.AdminPowerControlRequest_ForceOff,
	"GracefulRestart":  nicopb.AdminPowerControlRequest_GracefulRestart,
	"ForceRestart":     nicopb.AdminPowerControlRequest_ForceRestart,
	"ACPowercycle":     nicopb.AdminPowerControlRequest_ACPowercycle,
}

// ValidPowerActionNames returns the list of accepted action strings.
func ValidPowerActionNames() []string {
	names := make([]string, 0, len(validPowerActions))
	for k := range validPowerActions {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// AdminPower sends a Redfish power action to the given machine.
func (a *adminClient) AdminPower(ctx context.Context, machineID, action string) error {
	protoAction, ok := validPowerActions[action]
	if !ok {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("unknown power action %q (valid: %v)", action, ValidPowerActionNames()),
			"invalid_input",
			nil,
		)
	}
	if err := a.init(); err != nil {
		return err
	}
	_, err := a.forge.AdminPowerControl(ctx, &nicopb.AdminPowerControlRequest{
		MachineId: &machineID,
		Action:    protoAction,
	})
	if err != nil {
		return fmt.Errorf("admin_power(%s, %s): %w", machineID, action, err)
	}
	return nil
}

func (a *adminClient) ListMachines(ctx context.Context, onlyUnhealthy, onlyAboveSLA bool) ([]*AdminMachine, error) {
	log := activity.GetLogger(ctx)
	if err := a.init(); err != nil {
		return nil, err
	}

	// get the machine IDs
	ids, err := a.forge.FindMachineIds(ctx, &nicopb.MachineSearchConfig{
		IncludeDpus:          false,
		IncludeHistory:       false,
		IncludePredictedHost: false,
	})
	if err != nil {
		return nil, fmt.Errorf("admin_list_machines(): %w", err)
	}

	// now paginate over the machines and get their details
	// the maximum page size is 100.
	const pageSize = 100
	var all []*AdminMachine

	for start := 0; start < len(ids.MachineIds); start += pageSize {
		end := start + pageSize
		if end > len(ids.MachineIds) {
			end = len(ids.MachineIds)
		}

		log.Info("nico.admin_list_machines: processing batch", "start", start, "end", end)
		batch := ids.MachineIds[start:end]
		machineList, err := a.forge.FindMachinesByIds(ctx, &nicopb.MachinesByIdsRequest{
			MachineIds: batch,
		})
		if err != nil {
			return nil, fmt.Errorf("admin_list_machines(): %w", err)
		}

		for _, machine := range machineList.Machines {
			machineHealth := readMachineHealth(machine)
			if onlyUnhealthy && len(machineHealth.Alerts) == 0 {
				continue
			}

			stateSLA := convertStateSLA(machine.StateSla)
			if onlyAboveSLA && !stateSLA.TimeInStateAboveSLA {
				continue
			}

			// Map only a subset of relevant properties of the the legacy machine type.
			// We can add new properties as we need them, don't add everything.
			all = append(all, &AdminMachine{
				ID:          machine.Id.Id,
				State:       machine.State,
				StateReason: readStateReason(machine),
				StateSLA:    stateSLA,
				Metadata:    convertMachineMetadata(machine.Metadata),
				Interfaces:  readMachineInterfaces(machine),
				Health:      machineHealth,
			})
		}
	}

	return all, nil
}

// HealthOverrideAdd inserts a health report override for the given machine.
// The template parameter selects a well-known override payload (e.g. "host-update"
// creates HostUpdateInProgress with PreventAllocations).
func (a *adminClient) HealthOverrideAdd(ctx context.Context, machineID, template string) error {
	override, err := buildHealthOverride(template)
	if err != nil {
		return err
	}
	if err = a.init(); err != nil {
		return err
	}
	_, err = a.forge.InsertMachineHealthReport(ctx, &nicopb.InsertMachineHealthReportRequest{
		MachineId:         &nicopb.MachineId{Id: machineID},
		HealthReportEntry: override,
	})
	if err != nil {
		return fmt.Errorf("insert_health_report_override on %s (template=%s): %w", machineID, template, err)
	}
	return nil
}

// HealthOverrideRemove removes a health report override by source from the given machine.
// The template parameter identifies which override to remove (maps to the source field).
func (a *adminClient) HealthOverrideRemove(ctx context.Context, machineID, template string) error {
	source, err := templateToSource(template)
	if err != nil {
		return err
	}
	if err = a.init(); err != nil {
		return err
	}
	_, err = a.forge.RemoveMachineHealthReport(ctx, &nicopb.RemoveMachineHealthReportRequest{
		MachineId: &nicopb.MachineId{Id: machineID},
		Source:    source,
	})
	if err != nil {
		return fmt.Errorf("remove_health_report_override on %s (template=%s): %w", machineID, template, err)
	}
	return nil
}

// DpuReprovisionRestart triggers a DPU reprovisioning restart for the given machine.
// Equivalent to `carbide-admin-cli dpu reprovision restart --id <host-id>`.
func (a *adminClient) DpuReprovisionRestart(ctx context.Context, machineID string) error {
	if err := a.init(); err != nil {
		return err
	}
	_, err := a.forge.TriggerDpuReprovisioning(ctx, &nicopb.DpuReprovisioningRequest{
		MachineId:      &nicopb.MachineId{Id: machineID},
		Mode:           nicopb.DpuReprovisioningRequest_Restart,
		Initiator:      nicopb.UpdateInitiator_Automatic,
		UpdateFirmware: true,
	})
	if err != nil {
		return fmt.Errorf("trigger_dpu_reprovisioning restart on %s: %w", machineID, err)
	}
	return nil
}

// ValidateDpuTarget verifies the identities needed by a disruptive DPU action
// using the admin gRPC surface. This keeps gRPC-only deployments behind the
// same safety gate as deployments that can use the richer REST projection.
func (a *adminClient) ValidateDpuTarget(ctx context.Context, siteID string, req DpuTargetRequest) error {
	if req.HostMachineID == "" || req.DpuMachineID == "" {
		return dpuSafetyError("host_machine_id and dpu_machine_id are required")
	}
	if siteID == "" || (req.SiteID != "" && req.SiteID != siteID) {
		return dpuSafetyError("requested site must match the configured NICo site")
	}
	if err := a.init(); err != nil {
		return err
	}

	machines, err := a.forge.FindMachinesByIds(ctx, &nicopb.MachinesByIdsRequest{MachineIds: []*nicopb.MachineId{
		{Id: req.HostMachineID}, {Id: req.DpuMachineID},
	}})
	if err != nil {
		return fmt.Errorf("read host and DPU machines: %w", err)
	}
	var host, dpu *nicopb.Machine
	for _, machine := range machines.GetMachines() {
		switch machine.GetId().GetId() {
		case req.HostMachineID:
			host = machine
		case req.DpuMachineID:
			dpu = machine
		}
	}
	if host == nil || host.GetMachineType() != nicopb.MachineType_HOST ||
		dpu == nil || dpu.GetMachineType() != nicopb.MachineType_DPU {
		return dpuSafetyError("NICo host or DPU identity is missing or mismatched")
	}
	associatedHostID := dpu.GetStatus().GetAssociatedHostMachineId().GetId()
	if associatedHostID == "" {
		associatedHostID = dpu.GetAssociatedHostMachineId().GetId()
	}
	if associatedHostID != req.HostMachineID {
		return dpuSafetyError("NICo DPU host relation is mismatched")
	}

	instances, err := a.forge.FindInstanceByMachineID(ctx, &nicopb.MachineId{Id: req.HostMachineID})
	if err != nil {
		return fmt.Errorf("read host instance identity: %w", err)
	}
	if len(instances.GetInstances()) == 0 {
		if req.AcknowledgeAttachedInstance || req.ExpectedInstanceID != "" || req.ExpectedTenantID != "" {
			return dpuSafetyError("unassigned host cannot carry attached-instance acknowledgement or expected IDs")
		}
		return nil
	}
	if len(instances.GetInstances()) != 1 {
		return dpuSafetyError("NICo host has an ambiguous attached-instance identity")
	}
	instance := instances.GetInstances()[0]
	instanceID := instance.GetId().GetValue()
	tenantID := instance.GetConfig().GetTenant().GetTenantOrganizationId()
	if instanceID == "" || tenantID == "" || !req.AcknowledgeAttachedInstance ||
		req.ExpectedInstanceID != instanceID || req.ExpectedTenantID != tenantID {
		return dpuSafetyError("attached instance requires matching instance and tenant IDs and explicit acknowledgement")
	}
	return nil
}

// templateToSource maps a template name to its override source string.
func templateToSource(template string) (string, error) {
	switch template {
	case "host-update":
		return "overrides.host-update", nil
	case "request-repair":
		// NICo clears this source on a repair-tenant release labeled repair_status=Completed.
		return "repair-request", nil
	default:
		return "", fmt.Errorf("unknown health override template: %q (supported: host-update, request-repair)", template)
	}
}

// buildHealthOverride maps a template name to its proto HealthReportEntry.
func buildHealthOverride(template string) (*nicopb.HealthReportEntry, error) {
	source, err := templateToSource(template)
	if err != nil {
		return nil, err
	}
	switch template {
	case "host-update":
		return &nicopb.HealthReportEntry{
			Report: &nicopb.HealthReport{
				Source: source,
				Alerts: []*nicopb.HealthProbeAlert{{
					Id:              "HostUpdateInProgress",
					Message:         "Host update in progress (set by Maestro automation)",
					Classifications: []string{"PreventAllocations"},
				}},
			},
			Mode: nicopb.HealthReportApplyMode_Merge,
		}, nil
	case "request-repair":
		return &nicopb.HealthReportEntry{
			Report: &nicopb.HealthReport{
				Source: source,
				Alerts: []*nicopb.HealthProbeAlert{{
					Id:              "RequestRepair",
					Message:         "Repair requested (set by Maestro automation)",
					Classifications: []string{"PreventAllocations", "SuppressExternalAlerting"},
				}},
			},
			Mode: nicopb.HealthReportApplyMode_Merge,
		}, nil
	default:
		return nil, fmt.Errorf("no health override definition for template: %q", template)
	}
}

func (a *adminClient) BmcReset(ctx context.Context, machineID string) error {
	if err := a.init(); err != nil {
		return err
	}
	_, err := a.forge.AdminBmcReset(ctx, &nicopb.AdminBmcResetRequest{
		MachineId: &machineID,
	})
	if err != nil {
		return fmt.Errorf("admin_bmc_reset(%s): %w", machineID, err)
	}
	return nil
}

func (a *adminClient) Close() error {
	if a == nil || a.conn == nil {
		return nil
	}
	return a.conn.Close()
}
