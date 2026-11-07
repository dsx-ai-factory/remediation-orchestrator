// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/sdk/activity"
)

type resourceGetter[T any] func(*client, context.Context, string) (*T, error)

const defaultVPCPeeringReadyAttempts = 5

// instanceMachineRelation is the NICo relation name that embeds each
// instance's machine, which carries the hardware serial number.
const instanceMachineRelation = "Machine"

type unresolvedMachineNetworkContextError struct {
	msg string
}

func (e *unresolvedMachineNetworkContextError) Error() string {
	return e.msg
}

// routeClient routes exactly like routeEntry and returns that connection's
// REST client, so a REST-disabled configuration fails with
// nico_client_unavailable instead of dereferencing a nil client.
func (a *activities) routeClient(dataHall string) (*dataHallEntry, *client, error) {
	entry, err := a.routeEntry(dataHall)
	if err != nil {
		return nil, nil, err
	}
	client, err := entry.restClient()
	if err != nil {
		return nil, nil, err
	}
	return entry, client, nil
}

// routeResource reads one resource from the exactly routed connection. A
// notFoundError here means that connection does not know the resource; it
// never means another connection should be tried.
func routeResource[T any](
	ctx context.Context,
	activities *activities,
	dataHall string,
	resourceID string,
	get resourceGetter[T],
) (*dataHallEntry, *T, error) {
	entry, err := activities.routeEntry(dataHall)
	if err != nil {
		return nil, nil, err
	}
	client, err := entry.restClient()
	if err != nil {
		return nil, nil, err
	}
	resource, err := get(client, ctx, resourceID)
	if err != nil {
		return entry, nil, err
	}
	return entry, resource, nil
}

func (a *activities) GetInstanceActivity(ctx context.Context, args GetInstanceArgs) (*GetInstanceResult, error) {
	entry, instance, err := routeResource(ctx, a, args.DataHall, args.InstanceID, (*client).GetInstance)
	if err != nil {
		if !errors.As(err, new(*notFoundError)) {
			return nil, err
		}
		return &GetInstanceResult{Success: false, Error: err.Error()}, nil
	}

	activity.GetLogger(ctx).Info("nico.get_instance: ok", "cluster", entry.cluster, "instance_id", args.InstanceID)
	return &GetInstanceResult{Success: true, Cluster: entry.cluster, Instance: instance}, nil
}

func (a *activities) GetSubnetActivity(ctx context.Context, args GetSubnetArgs) (*GetSubnetResult, error) {
	entry, subnet, err := routeResource(ctx, a, args.DataHall, args.SubnetID, (*client).GetSubnet)
	if err != nil {
		if !errors.As(err, new(*notFoundError)) {
			return nil, err
		}
		return &GetSubnetResult{Success: false, Error: err.Error()}, nil
	}

	activity.GetLogger(ctx).Info("nico.get_subnet: ok", "cluster", entry.cluster, "subnet_id", args.SubnetID)
	return &GetSubnetResult{Success: true, Cluster: entry.cluster, Subnet: subnet}, nil
}

func (a *activities) GetVPCActivity(ctx context.Context, args GetVPCArgs) (*GetVPCResult, error) {
	entry, vpc, err := routeResource(ctx, a, args.DataHall, args.VPCID, (*client).GetVPC)
	if err != nil {
		if !errors.As(err, new(*notFoundError)) {
			return nil, err
		}
		return &GetVPCResult{Success: false, Error: err.Error()}, nil
	}

	activity.GetLogger(ctx).Info("nico.get_vpc: ok", "cluster", entry.cluster, "vpc_id", args.VPCID)
	return &GetVPCResult{Success: true, Cluster: entry.cluster, VPC: vpc}, nil
}

func (a *activities) ResolveMachineNetworkContextActivity(ctx context.Context, args ResolveMachineNetworkContextArgs) (*ResolveMachineNetworkContextResult, error) {
	if args.MachineID == "" {
		return &ResolveMachineNetworkContextResult{Success: false, Error: "machine_id is required"}, nil
	}

	entry, machine, err := a.routeMachine(ctx, args.DataHall, args.MachineID)
	if err != nil {
		if !errors.As(err, new(*notFoundError)) {
			return nil, err
		}
		return &ResolveMachineNetworkContextResult{Success: false, Error: err.Error()}, nil
	}

	if machine.ID == "" {
		machine.ID = args.MachineID
	}
	machine.DataHall = entry.cluster

	machineCtx, err := resolveMachineNetworkContext(ctx, entry, machine)
	if err != nil {
		var unresolved *unresolvedMachineNetworkContextError
		if errors.As(err, &unresolved) || errors.As(err, new(*notFoundError)) {
			return &ResolveMachineNetworkContextResult{Success: false, Error: err.Error(), Cluster: entry.cluster}, nil
		}
		return nil, err
	}

	activity.GetLogger(ctx).Info(
		"nico.resolve_machine_network_context: ok",
		"cluster", entry.cluster,
		"machine_id", args.MachineID,
		"site_id", machineCtx.SiteID,
		"target_vpc_id", machineCtx.TargetVPCID,
	)
	return &ResolveMachineNetworkContextResult{Success: true, Cluster: entry.cluster, Context: machineCtx}, nil
}

func (a *activities) ResolveBreakfixNetworkContextActivity(ctx context.Context, args ResolveBreakfixNetworkContextArgs) (*ResolveBreakfixNetworkContextResult, error) {
	if args.SiteID == "" {
		return &ResolveBreakfixNetworkContextResult{Success: false, Error: "site_id is required"}, nil
	}

	entry, _, err := a.routeClient(args.DataHall)
	if err != nil {
		return nil, err
	}
	if args.MaestroVPCID == "" && args.MaestroVPCQuery == "" {
		if entry.maestroVPCID == "" {
			return &ResolveBreakfixNetworkContextResult{
				Success: false,
				Error:   "maestro_vpc_id is not configured",
				Cluster: entry.cluster,
			}, nil
		}
		args.MaestroVPCID = entry.maestroVPCID
	}

	breakfixContext, err := resolveBreakfixNetworkContext(ctx, entry, args)
	if err != nil {
		var unresolved *unresolvedMachineNetworkContextError
		if errors.As(err, &unresolved) || errors.As(err, new(*notFoundError)) {
			return &ResolveBreakfixNetworkContextResult{Success: false, Error: err.Error(), Cluster: entry.cluster}, nil
		}
		return nil, err
	}

	activity.GetLogger(ctx).Info(
		"nico.resolve_breakfix_network_context: ok",
		"cluster", entry.cluster,
		"site_id", breakfixContext.SiteID,
		"maestro_vpc_id", breakfixContext.MaestroVPCID,
		"breakfix_vpc_id", breakfixContext.BreakfixVPCID,
	)
	return &ResolveBreakfixNetworkContextResult{Success: true, Cluster: entry.cluster, Context: breakfixContext}, nil
}

func resolveMachineNetworkContext(ctx context.Context, entry *dataHallEntry, machine *Machine) (*MachineNetworkContext, error) {
	resolved := &MachineNetworkContext{
		MachineID:  machine.ID,
		Hostname:   machine.Hostname,
		DataHall:   entry.cluster,
		SiteID:     firstNonEmpty(machine.SiteID, entry.siteID),
		TenantID:   machine.TenantID,
		InstanceID: machine.InstanceID,
		Machine:    machine,
	}

	applyInstanceToMachineNetworkContext(resolved, machine.Instance)
	if resolved.InstanceID == "" {
		return nil, &unresolvedMachineNetworkContextError{msg: fmt.Sprintf("machine %q does not have an attached instance", machine.ID)}
	}

	if resolved.TargetVPCID == "" {
		instance, err := entry.client.GetInstance(ctx, resolved.InstanceID)
		if err != nil {
			return nil, fmt.Errorf("get instance %q for machine %q: %w", resolved.InstanceID, machine.ID, err)
		}
		applyFetchedInstanceToMachineNetworkContext(resolved, instance)
	}

	if resolved.TargetVPCID == "" {
		subnet, err := resolveTargetSubnet(ctx, entry, resolved)
		if err != nil {
			return nil, err
		}
		resolved.Subnet = subnet
		resolved.SubnetID = subnet.ID
		resolved.TargetVPCID = subnet.VPCID
		resolved.SiteID = firstNonEmpty(firstNonEmpty(resolved.SiteID, subnet.SiteID), entry.siteID)
	}

	if resolved.TargetVPCID == "" {
		return nil, &unresolvedMachineNetworkContextError{msg: fmt.Sprintf("machine %q is attached to instance %q without a resolvable VPC", machine.ID, resolved.InstanceID)}
	}

	if resolved.SiteID == "" || resolved.TenantID == "" {
		vpc, err := entry.client.GetVPC(ctx, resolved.TargetVPCID)
		if err != nil {
			return nil, fmt.Errorf("get VPC %q for machine %q: %w", resolved.TargetVPCID, machine.ID, err)
		}
		resolved.TargetVPC = vpc
		resolved.SiteID = firstNonEmpty(firstNonEmpty(resolved.SiteID, vpc.SiteID), entry.siteID)
		resolved.TenantID = firstNonEmpty(resolved.TenantID, vpc.TenantID)
	}

	if resolved.SiteID == "" {
		return nil, &unresolvedMachineNetworkContextError{msg: fmt.Sprintf("machine %q target VPC %q does not have a resolvable site_id", machine.ID, resolved.TargetVPCID)}
	}

	return resolved, nil
}

func resolveBreakfixNetworkContext(
	ctx context.Context,
	entry *dataHallEntry,
	args ResolveBreakfixNetworkContextArgs,
) (*BreakfixNetworkContext, error) {
	maestroVPC, err := resolveInfrastructureVPC(ctx, entry, args.SiteID, "Maestro", args.MaestroVPCID, args.MaestroVPCQuery)
	if err != nil {
		return nil, err
	}
	breakfixVPC, err := resolveInfrastructureVPC(ctx, entry, args.SiteID, "Break-Fix", args.BreakfixVPCID, args.BreakfixVPCQuery)
	if err != nil {
		return nil, err
	}
	if maestroVPC.ID == breakfixVPC.ID {
		return nil, &unresolvedMachineNetworkContextError{msg: fmt.Sprintf("Maestro VPC and Break-Fix VPC both resolve to %q", maestroVPC.ID)}
	}

	return &BreakfixNetworkContext{
		DataHall:      entry.cluster,
		SiteID:        args.SiteID,
		MaestroVPCID:  maestroVPC.ID,
		BreakfixVPCID: breakfixVPC.ID,
		MaestroVPC:    maestroVPC,
		BreakfixVPC:   breakfixVPC,
	}, nil
}

func resolveInfrastructureVPC(ctx context.Context, entry *dataHallEntry, siteID, role, vpcID, query string) (*VPC, error) {
	if vpcID != "" {
		vpc, err := entry.client.GetVPC(ctx, vpcID)
		if err != nil {
			return nil, fmt.Errorf("get %s VPC %q: %w", role, vpcID, err)
		}
		if vpc.ID == "" {
			vpc.ID = vpcID
		}
		return validateInfrastructureVPC(vpc, siteID, role)
	}
	if query == "" {
		return nil, &unresolvedMachineNetworkContextError{msg: fmt.Sprintf("%s VPC ID or query is required", role)}
	}

	var candidates []*VPC
	for pageNumber := defaultPageNumber; ; pageNumber++ {
		vpcs, err := entry.client.ListVPCs(ctx, VPCFilter{
			SiteID:     siteID,
			Query:      query,
			PageNumber: pageNumber,
			PageSize:   defaultPageSize,
		})
		if err != nil {
			return nil, fmt.Errorf("list %s VPCs for site %q page %d: %w", role, siteID, pageNumber, err)
		}
		for _, vpc := range vpcs {
			if vpc == nil || vpc.ID == "" {
				continue
			}
			if vpc.SiteID != "" && vpc.SiteID != siteID {
				continue
			}
			candidates = append(candidates, vpc)
		}
		if len(vpcs) < defaultPageSize {
			break
		}
	}
	if len(candidates) == 0 {
		return nil, &unresolvedMachineNetworkContextError{msg: fmt.Sprintf("no %s VPC found for site %q with query %q", role, siteID, query)}
	}
	if len(candidates) > 1 {
		return nil, &unresolvedMachineNetworkContextError{msg: fmt.Sprintf("%s VPC lookup for site %q with query %q returned %d candidates", role, siteID, query, len(candidates))}
	}
	return candidates[0], nil
}

func validateInfrastructureVPC(vpc *VPC, siteID, role string) (*VPC, error) {
	if vpc == nil || vpc.ID == "" {
		return nil, &unresolvedMachineNetworkContextError{msg: fmt.Sprintf("%s VPC response does not include an ID", role)}
	}
	if vpc.SiteID != "" && vpc.SiteID != siteID {
		return nil, &unresolvedMachineNetworkContextError{msg: fmt.Sprintf("%s VPC %q belongs to site %q, not %q", role, vpc.ID, vpc.SiteID, siteID)}
	}
	return vpc, nil
}

func applyInstanceToMachineNetworkContext(resolved *MachineNetworkContext, instance *Instance) {
	if instance == nil {
		return
	}
	resolved.Instance = instance
	resolved.InstanceID = firstNonEmpty(resolved.InstanceID, instance.ID)
	resolved.SiteID = firstNonEmpty(resolved.SiteID, instance.SiteID)
	resolved.TenantID = firstNonEmpty(resolved.TenantID, instance.TenantID)
	resolved.TargetVPCID = firstNonEmpty(resolved.TargetVPCID, instance.VPCID)
	if len(instance.Interfaces) > 0 {
		resolved.Interfaces = instance.Interfaces
		resolved.IPAddresses = collectInterfaceIPAddresses(instance.Interfaces)
	}
}

func applyFetchedInstanceToMachineNetworkContext(resolved *MachineNetworkContext, instance *Instance) {
	if instance == nil {
		return
	}
	resolved.Instance = instance
	resolved.InstanceID = firstNonEmpty(instance.ID, resolved.InstanceID)
	resolved.SiteID = firstNonEmpty(instance.SiteID, resolved.SiteID)
	resolved.TenantID = firstNonEmpty(instance.TenantID, resolved.TenantID)
	resolved.TargetVPCID = firstNonEmpty(instance.VPCID, resolved.TargetVPCID)
	if len(instance.Interfaces) > 0 {
		resolved.Interfaces = instance.Interfaces
		resolved.IPAddresses = collectInterfaceIPAddresses(instance.Interfaces)
	}
}

func resolveTargetSubnet(ctx context.Context, entry *dataHallEntry, resolved *MachineNetworkContext) (*Subnet, error) {
	var missingSubnetErrors []error
	for _, instanceInterface := range resolved.Interfaces {
		if instanceInterface.SubnetID == "" {
			continue
		}
		subnet, err := entry.client.GetSubnet(ctx, instanceInterface.SubnetID)
		if err != nil {
			if errors.As(err, new(*notFoundError)) {
				missingSubnetErrors = append(missingSubnetErrors, err)
				continue
			}
			return nil, fmt.Errorf("get subnet %q for instance %q: %w", instanceInterface.SubnetID, resolved.InstanceID, err)
		}
		if subnet.VPCID == "" {
			missingSubnetErrors = append(missingSubnetErrors, &unresolvedMachineNetworkContextError{
				msg: fmt.Sprintf("subnet %q for instance %q does not include vpc_id", subnet.ID, resolved.InstanceID),
			})
			continue
		}
		return subnet, nil
	}
	if len(missingSubnetErrors) > 0 {
		return nil, errors.Join(missingSubnetErrors...)
	}
	return nil, &unresolvedMachineNetworkContextError{
		msg: fmt.Sprintf("instance %q does not include a VPC ID or interface subnet ID", resolved.InstanceID),
	}
}

func collectInterfaceIPAddresses(interfaces []InstanceInterface) []string {
	seen := map[string]bool{}
	var ips []string
	for _, instanceInterface := range interfaces {
		for _, ip := range instanceInterface.IPAddresses {
			if ip == "" || seen[ip] {
				continue
			}
			seen[ip] = true
			ips = append(ips, ip)
		}
	}
	return ips
}

func (a *activities) ListVPCsActivity(ctx context.Context, args ListVPCsArgs) (*ListVPCsResult, error) {
	entry, client, err := a.routeClient(args.DataHall)
	if err != nil {
		return nil, err
	}

	vpcs, err := client.ListVPCs(ctx, VPCFilter{
		SiteID: args.SiteID,
		Query:  args.Query,
		Status: args.Status,
	})
	if err != nil {
		return &ListVPCsResult{Success: false, Error: err.Error(), Cluster: entry.cluster}, err
	}
	activity.GetLogger(ctx).Info("nico.list_vpcs: ok", "cluster", entry.cluster, "site_id", args.SiteID, "count", len(vpcs))
	return &ListVPCsResult{Success: true, Cluster: entry.cluster, VPCs: vpcs, Count: len(vpcs)}, nil
}

func (a *activities) listInstancesActivity(ctx context.Context, args ListInstancesArgs) (*ListInstancesResult, error) {
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	instances, err := a.listInstances(ctx, entry.cluster, args.Status)
	if err != nil {
		return &ListInstancesResult{Success: false, Error: err.Error(), DataHall: entry.cluster}, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.list_instances: ok",
		"data_hall", entry.cluster, "site_id", entry.siteID, "status_filter", args.Status, "count", len(instances))
	return &ListInstancesResult{Success: true, DataHall: entry.cluster, Instances: instances, Count: len(instances)}, nil
}

// listInstances is the activity's work as a plain function, so Go callers can
// reach it without an activity context.
func (a *activities) listInstances(ctx context.Context, dataHall, status string) ([]*Instance, error) {
	if status != "" && !validInstanceStatus(status) {
		return nil, nonRetryableNICoError(fmt.Errorf("unknown instance status %q", status))
	}
	entry, err := a.routeEntry(dataHall)
	if err != nil {
		return nil, err
	}
	if entry.siteID == "" {
		return nil, nonRetryableNICoError(fmt.Errorf("site_id is not configured for data hall %q", entry.cluster))
	}
	vpcID, err := deriveTenantOperationsVPCID(entry.siteID)
	if err != nil {
		return nil, nonRetryableNICoError(fmt.Errorf("derive tenant operations VPC ID for data hall %q: %w", entry.cluster, err))
	}
	client, err := entry.restClient()
	if err != nil {
		return nil, err
	}
	return listAllInstancesInVPC(ctx, client, InstanceFilter{VPCID: vpcID, Status: status})
}

// listAllInstancesInVPC pages through every instance matching filter with the
// Machine relation expanded, until a short page signals the end. Callers set
// the identifying fields (VPCID, SiteID, Status); the helper owns pagination
// and the relation expansion.
func listAllInstancesInVPC(ctx context.Context, c *client, filter InstanceFilter) ([]*Instance, error) {
	filter.IncludeRelations = []string{instanceMachineRelation}
	filter.PageSize = defaultPageSize
	var all []*Instance
	for pageNumber := defaultPageNumber; ; pageNumber++ {
		filter.PageNumber = pageNumber
		instances, err := c.ListInstances(ctx, filter)
		if err != nil {
			return nil, fmt.Errorf("list instances for VPC %q page %d: %w", filter.VPCID, pageNumber, err)
		}
		all = append(all, instances...)
		if len(instances) < defaultPageSize {
			return all, nil
		}
	}
}

func (a *activities) CreateVPCActivity(ctx context.Context, args CreateVPCArgs) (*CreateVPCResult, error) {
	entry, client, err := a.routeClient(args.DataHall)
	if err != nil {
		return nil, err
	}

	vpc, err := client.CreateVPC(ctx, VPCCreateRequest{
		ID:          args.VPCID,
		Name:        args.Name,
		SiteID:      args.SiteID,
		Description: args.Description,
		Labels:      args.Labels,
	})
	if err != nil {
		return &CreateVPCResult{Success: false, Error: err.Error(), Cluster: entry.cluster}, err
	}
	activity.GetLogger(ctx).Info(
		"nico.create_vpc: accepted",
		"cluster", entry.cluster,
		"site_id", args.SiteID,
		"vpc_id", vpc.ID,
	)
	return &CreateVPCResult{Success: true, Cluster: entry.cluster, VPC: vpc}, nil
}

func (a *activities) EnsureTenantOperationsVPCActivity(ctx context.Context, args EnsureTenantOperationsVPCArgs) (*EnsureTenantOperationsVPCResult, error) {
	entry, client, err := a.routeClient(args.DataHall)
	if err != nil {
		return nil, err
	}

	vpc, created, err := ensureTenantOperationsVPC(ctx, client, args.SiteID)
	if err != nil {
		return &EnsureTenantOperationsVPCResult{Success: false, Error: err.Error(), Cluster: entry.cluster}, err
	}
	activity.GetLogger(ctx).Info(
		"nico.ensure_tenant_operations_vpc: ok",
		"cluster", entry.cluster,
		"site_id", args.SiteID,
		"vpc_id", vpc.ID,
		"created", created,
	)
	return &EnsureTenantOperationsVPCResult{
		Success: true,
		Cluster: entry.cluster,
		Created: created,
		VPC:     vpc,
	}, nil
}

func (a *activities) CreateVPCPeeringActivity(ctx context.Context, args CreateVPCPeeringArgs) (*CreateVPCPeeringResult, error) {
	entry, client, err := a.routeClient(args.DataHall)
	if err != nil {
		return nil, err
	}

	peering, err := client.CreateVPCPeering(ctx, VPCPeeringCreateRequest{
		VPC1ID: args.VPC1ID,
		VPC2ID: args.VPC2ID,
		SiteID: args.SiteID,
	})
	if err != nil {
		return &CreateVPCPeeringResult{Success: false, Error: err.Error(), Cluster: entry.cluster}, err
	}
	activity.GetLogger(ctx).Info(
		"nico.create_vpc_peering: accepted",
		"cluster", entry.cluster,
		"site_id", args.SiteID,
		"peering_id", peering.ID,
	)
	return &CreateVPCPeeringResult{Success: true, Cluster: entry.cluster, Peering: peering}, nil
}

func (a *activities) ListVPCPeeringsActivity(ctx context.Context, args ListVPCPeeringsArgs) (*ListVPCPeeringsResult, error) {
	entry, client, err := a.routeClient(args.DataHall)
	if err != nil {
		return nil, err
	}

	peerings, err := client.ListVPCPeerings(ctx, VPCPeeringFilter{SiteID: args.SiteID})
	if err != nil {
		return &ListVPCPeeringsResult{Success: false, Error: err.Error(), Cluster: entry.cluster}, err
	}
	activity.GetLogger(ctx).Info("nico.list_vpc_peerings: ok", "cluster", entry.cluster, "site_id", args.SiteID, "count", len(peerings))
	return &ListVPCPeeringsResult{
		Success:  true,
		Cluster:  entry.cluster,
		Peerings: peerings,
		Count:    len(peerings),
	}, nil
}

func (a *activities) GetVPCPeeringActivity(ctx context.Context, args GetVPCPeeringArgs) (*GetVPCPeeringResult, error) {
	entry, peering, err := routeResource(ctx, a, args.DataHall, args.PeeringID, (*client).GetVPCPeering)
	if err != nil {
		if !errors.As(err, new(*notFoundError)) {
			return nil, err
		}
		return &GetVPCPeeringResult{Success: false, Error: err.Error()}, nil
	}

	activity.GetLogger(ctx).Info("nico.get_vpc_peering: ok", "cluster", entry.cluster, "peering_id", args.PeeringID)
	return &GetVPCPeeringResult{Success: true, Cluster: entry.cluster, Peering: peering}, nil
}

// DeleteVPCPeeringActivity is idempotent: a peering the routed connection
// no longer knows counts as deleted.
func (a *activities) DeleteVPCPeeringActivity(ctx context.Context, args DeleteVPCPeeringArgs) (*DeleteVPCPeeringResult, error) {
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.restClient()
	if err != nil {
		return nil, err
	}

	if err := client.DeleteVPCPeering(ctx, args.PeeringID); err != nil {
		if errors.As(err, new(*notFoundError)) {
			return &DeleteVPCPeeringResult{
				Success:   true,
				Cluster:   entry.cluster,
				PeeringID: args.PeeringID,
			}, nil
		}
		return &DeleteVPCPeeringResult{
			Success:   false,
			Error:     err.Error(),
			Cluster:   entry.cluster,
			PeeringID: args.PeeringID,
		}, err
	}
	activity.GetLogger(ctx).Info("nico.delete_vpc_peering: accepted", "cluster", entry.cluster, "peering_id", args.PeeringID)
	return &DeleteVPCPeeringResult{
		Success:   true,
		Cluster:   entry.cluster,
		PeeringID: args.PeeringID,
	}, nil
}

func (a *activities) EnsureVPCPeeringActivity(ctx context.Context, args EnsureVPCPeeringArgs) (*EnsureVPCPeeringResult, error) {
	result := &EnsureVPCPeeringResult{}
	if args.VPC1ID == "" || args.VPC2ID == "" || args.SiteID == "" {
		result.Error = "vpc1_id, vpc2_id, and site_id are required"
		return result, nil
	}
	if args.VPC1ID == args.VPC2ID {
		result.Error = fmt.Sprintf("cannot peer VPC %q with itself", args.VPC1ID)
		return result, nil
	}

	entry, client, err := a.routeClient(args.DataHall)
	if err != nil {
		return nil, err
	}
	result.Cluster = entry.cluster

	peering, err := findExistingVPCPeering(ctx, entry, args)
	if err != nil {
		result.Error = err.Error()
		return result, err
	}
	if peering != nil {
		result.Reused = true
		return a.finishEnsureVPCPeering(ctx, entry, result, peering, args.MaxWaitAttempts)
	}

	peering, err = client.CreateVPCPeering(ctx, VPCPeeringCreateRequest{
		VPC1ID: args.VPC1ID,
		VPC2ID: args.VPC2ID,
		SiteID: args.SiteID,
	})
	if err != nil {
		result.Error = err.Error()
		return result, err
	}

	result.Created = true
	return a.finishEnsureVPCPeering(ctx, entry, result, peering, args.MaxWaitAttempts)
}

func findExistingVPCPeering(ctx context.Context, entry *dataHallEntry, args EnsureVPCPeeringArgs) (*VPCPeering, error) {
	for pageNumber := defaultPageNumber; ; pageNumber++ {
		peerings, err := entry.client.ListVPCPeerings(ctx, VPCPeeringFilter{
			SiteID:     args.SiteID,
			PageNumber: pageNumber,
			PageSize:   defaultPageSize,
		})
		if err != nil {
			return nil, fmt.Errorf("list VPC peerings for site %q page %d: %w", args.SiteID, pageNumber, err)
		}
		if peering := FindVPCPeeringByVPCPair(peerings, args.SiteID, args.VPC1ID, args.VPC2ID); peering != nil {
			return peering, nil
		}
		if len(peerings) < defaultPageSize {
			return nil, nil
		}
	}
}

func (a *activities) finishEnsureVPCPeering(
	ctx context.Context,
	entry *dataHallEntry,
	result *EnsureVPCPeeringResult,
	peering *VPCPeering,
	maxWaitAttempts int,
) (*EnsureVPCPeeringResult, error) {
	peering, attempts, err := a.waitForVPCPeeringReady(ctx, entry, peering, maxWaitAttempts)
	result.Peering = peering
	result.Attempts = attempts
	if peering != nil {
		result.PeeringID = peering.ID
		result.Ready = peering.IsReady()
	}
	if err != nil {
		result.Error = err.Error()
		var unresolved *unresolvedMachineNetworkContextError
		if errors.As(err, &unresolved) {
			return result, nil
		}
		return result, err
	}

	result.Success = true
	activity.GetLogger(ctx).Info(
		"nico.ensure_vpc_peering: ready",
		"cluster", result.Cluster,
		"site_id", peering.SiteID,
		"peering_id", peering.ID,
		"reused", result.Reused,
		"created", result.Created,
		"attempts", result.Attempts,
	)
	return result, nil
}

func (a *activities) waitForVPCPeeringReady(
	ctx context.Context,
	entry *dataHallEntry,
	peering *VPCPeering,
	maxAttempts int,
) (*VPCPeering, int, error) {
	if maxAttempts <= 0 {
		maxAttempts = defaultVPCPeeringReadyAttempts
	}
	current := peering
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if current == nil {
			return nil, attempt, &unresolvedMachineNetworkContextError{msg: "VPC peering response is empty"}
		}
		if current.ID == "" {
			return current, attempt, &unresolvedMachineNetworkContextError{msg: "VPC peering response does not include id"}
		}
		if current.IsReady() {
			return current, attempt, nil
		}
		if current.IsTerminalFailure() {
			return current, attempt, &unresolvedMachineNetworkContextError{
				msg: fmt.Sprintf("VPC peering %q is in terminal status %q", current.ID, current.Status),
			}
		}
		if current.Status == VPCPeeringStatusDeleting {
			return current, attempt, &unresolvedMachineNetworkContextError{
				msg: fmt.Sprintf("VPC peering %q is deleting", current.ID),
			}
		}
		if attempt == maxAttempts {
			break
		}
		if a.waitForVPCPeeringPoll != nil {
			if err := a.waitForVPCPeeringPoll(ctx); err != nil {
				return current, attempt, fmt.Errorf("wait to poll VPC peering %q: %w", current.ID, err)
			}
		}

		next, err := entry.client.GetVPCPeering(ctx, current.ID)
		if err != nil {
			if errors.As(err, new(*notFoundError)) {
				return current, attempt, &unresolvedMachineNetworkContextError{
					msg: fmt.Sprintf("VPC peering %q disappeared while waiting for Ready", current.ID),
				}
			}
			return current, attempt, fmt.Errorf("get VPC peering %q: %w", current.ID, err)
		}
		if next.ID == "" {
			next.ID = current.ID
		}
		current = next
	}
	return current, maxAttempts, &unresolvedMachineNetworkContextError{
		msg: fmt.Sprintf("VPC peering %q did not become %q after %d checks", current.ID, VPCPeeringStatusReady, maxAttempts),
	}
}

func waitForVPCPeeringPoll(ctx context.Context) error {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
