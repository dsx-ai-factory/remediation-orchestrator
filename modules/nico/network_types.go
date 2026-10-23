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

import "github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"

// GetInstanceArgs identifies a NICo instance on one named data hall.
type GetInstanceArgs struct {
	InstanceID string `json:"instance_id"`
	DataHall   string `json:"data_hall,omitempty"`
}

// GetInstanceResult contains a NICo instance lookup result.
type GetInstanceResult struct {
	Success  bool      `json:"success"`
	Error    string    `json:"error,omitempty"`
	Cluster  string    `json:"cluster,omitempty"`
	Instance *Instance `json:"instance,omitempty"`
}

func (r *GetInstanceResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":  scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":    scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":  scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"instance": scriptrt.MakeStarValue("The NICo instance", r.Instance),
	}
}

// GetSubnetArgs identifies a NICo subnet on one named data hall.
type GetSubnetArgs struct {
	SubnetID string `json:"subnet_id"`
	DataHall string `json:"data_hall,omitempty"`
}

// GetSubnetResult contains a NICo subnet lookup result.
type GetSubnetResult struct {
	Success bool    `json:"success"`
	Error   string  `json:"error,omitempty"`
	Cluster string  `json:"cluster,omitempty"`
	Subnet  *Subnet `json:"subnet,omitempty"`
}

func (r *GetSubnetResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"subnet":  scriptrt.MakeStarValue("The NICo subnet", r.Subnet),
	}
}

// GetVPCArgs identifies a NICo VPC on one named data hall.
type GetVPCArgs struct {
	VPCID    string `json:"vpc_id"`
	DataHall string `json:"data_hall,omitempty"`
}

// GetVPCResult contains a NICo VPC lookup result.
type GetVPCResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Cluster string `json:"cluster,omitempty"`
	VPC     *VPC   `json:"vpc,omitempty"`
}

func (r *GetVPCResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"vpc":     scriptrt.MakeStarValue("The NICo VPC", r.VPC),
	}
}

// ListInstancesArgs identifies the VPC whose instances should be listed.
type ListInstancesArgs struct {
	VPCID    string `json:"vpc_id"`
	SiteID   string `json:"site_id,omitempty"`
	DataHall string `json:"data_hall,omitempty"`
}

// ListInstancesResult contains the instances of one VPC, each with its
// Machine relation expanded so callers can read the hardware serial number.
// This is the raw record of a VPC the caller names. To list what is claimed
// into a data hall, use list_claimed_nodes: it resolves the hall's
// tenant-operations VPC and returns the trimmed ClaimedNode projection.
type ListInstancesResult struct {
	Success   bool        `json:"success"`
	Error     string      `json:"error,omitempty"`
	DataHall  string      `json:"data_hall,omitempty"`
	Instances []*Instance `json:"instances,omitempty"`
	Count     int         `json:"count"`
}

func (r *ListInstancesResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":   scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":     scriptrt.MakeStarValue("Error message if failed", r.Error),
		"data_hall": scriptrt.MakeStarValue("Source data hall label", r.DataHall),
		"instances": scriptrt.MakeStarValue("Instances returned by NICo, each with .machine expanded", instancesAsStarValues(r.Instances)),
		"count":     scriptrt.MakeStarValue("Number of instances returned", r.Count),
	}
}

// CreateVPCArgs contains the NICo VPC fields and data hall routing context.
type CreateVPCArgs struct {
	VPCID       string            `json:"vpc_id,omitempty"`
	Name        string            `json:"name"`
	SiteID      string            `json:"site_id"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	DataHall    string            `json:"data_hall,omitempty"`
}

// CreateVPCResult contains the VPC accepted by NICo.
type CreateVPCResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Cluster string `json:"cluster,omitempty"`
	VPC     *VPC   `json:"vpc,omitempty"`
}

func (r *CreateVPCResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"vpc":     scriptrt.MakeStarValue("The NICo VPC", r.VPC),
	}
}

// EnsureTenantOperationsVPCArgs identifies the persistent tenant-operations VPC for a site.
type EnsureTenantOperationsVPCArgs struct {
	SiteID   string `json:"site_id"`
	DataHall string `json:"data_hall,omitempty"`
}

// EnsureTenantOperationsVPCResult reports the deterministic VPC in its current
// status and whether it was created. Existence does not imply readiness.
type EnsureTenantOperationsVPCResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Cluster string `json:"cluster,omitempty"`
	Created bool   `json:"created"`
	VPC     *VPC   `json:"vpc,omitempty"`
}

func (r *EnsureTenantOperationsVPCResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the operation succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"created": scriptrt.MakeStarValue("Whether Maestro created the VPC", r.Created),
		"vpc":     scriptrt.MakeStarValue("The deterministic tenant-operations VPC", r.VPC),
	}
}

// EnsureDynamicBreakfixPeeringArgs identifies an on-demand break-fix connection.
type EnsureDynamicBreakfixPeeringArgs struct {
	SiteID          string `json:"site_id"`
	DataHall        string `json:"data_hall,omitempty"`
	MaxWaitAttempts int    `json:"max_wait_attempts,omitempty"`
}

// EnsureDynamicBreakfixPeeringResult contains the Ready on-demand VPC peering.
type EnsureDynamicBreakfixPeeringResult struct {
	Success                         bool                    `json:"success"`
	Error                           string                  `json:"error,omitempty"`
	Cluster                         string                  `json:"cluster,omitempty"`
	Context                         *BreakfixNetworkContext `json:"context,omitempty"`
	TenantOperationsVPCCreated      bool                    `json:"tenant_operations_vpc_created"`
	TenantOperationsVPCReady        bool                    `json:"tenant_operations_vpc_ready"`
	TenantOperationsVPCWaitAttempts int                     `json:"tenant_operations_vpc_wait_attempts"`
	PeeringID                       string                  `json:"peering_id,omitempty"`
	Peering                         *VPCPeering             `json:"peering,omitempty"`
	PeeringReady                    bool                    `json:"peering_ready"`
	PeeringCreated                  bool                    `json:"peering_created"`
	PeeringReused                   bool                    `json:"peering_reused"`
	PeeringWaitAttempts             int                     `json:"peering_wait_attempts"`
}

func (r *EnsureDynamicBreakfixPeeringResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":                             scriptrt.MakeStarValue("Whether the dynamic peering is Ready", r.Success),
		"error":                               scriptrt.MakeStarValue("Error message if the dynamic peering is not Ready", r.Error),
		"cluster":                             scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"context":                             scriptrt.MakeStarValue("Resolved Maestro and break-fix network context", r.Context),
		"tenant_operations_vpc_created":       scriptrt.MakeStarValue("Whether Maestro created the tenant-operations VPC", r.TenantOperationsVPCCreated),
		"tenant_operations_vpc_ready":         scriptrt.MakeStarValue("Whether NICo reports the tenant-operations VPC as Ready", r.TenantOperationsVPCReady),
		"tenant_operations_vpc_wait_attempts": scriptrt.MakeStarValue("Number of tenant-operations VPC readiness checks", r.TenantOperationsVPCWaitAttempts),
		"peering_id":                          scriptrt.MakeStarValue("Dynamic VPC peering ID", r.PeeringID),
		"peering":                             scriptrt.MakeStarValue("Dynamic NICo VPC peering", r.Peering),
		"peering_ready":                       scriptrt.MakeStarValue("Whether NICo reports the peering as Ready", r.PeeringReady),
		"peering_created":                     scriptrt.MakeStarValue("Whether Maestro created the peering", r.PeeringCreated),
		"peering_reused":                      scriptrt.MakeStarValue("Whether Maestro reused the peering", r.PeeringReused),
		"peering_wait_attempts":               scriptrt.MakeStarValue("Number of bounded peering readiness checks", r.PeeringWaitAttempts),
	}
}

// ResolveMachineNetworkContextArgs identifies a machine to resolve for repair networking.
type ResolveMachineNetworkContextArgs struct {
	MachineID string `json:"machine_id"`
	DataHall  string `json:"data_hall,omitempty"`
}

// MachineNetworkContext is the NICo-derived context needed to peer into a tenant VPC.
type MachineNetworkContext struct {
	MachineID   string              `json:"machine_id"`
	Hostname    string              `json:"hostname,omitempty"`
	DataHall    string              `json:"data_hall,omitempty"`
	SiteID      string              `json:"site_id,omitempty"`
	TenantID    string              `json:"tenant_id,omitempty"`
	InstanceID  string              `json:"instance_id,omitempty"`
	TargetVPCID string              `json:"target_vpc_id,omitempty"`
	SubnetID    string              `json:"subnet_id,omitempty"`
	IPAddresses []string            `json:"ip_addresses,omitempty"`
	Interfaces  []InstanceInterface `json:"interfaces,omitempty"`
	Machine     *Machine            `json:"machine,omitempty"`
	Instance    *Instance           `json:"instance,omitempty"`
	Subnet      *Subnet             `json:"subnet,omitempty"`
	TargetVPC   *VPC                `json:"target_vpc,omitempty"`
}

func (c *MachineNetworkContext) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"machine_id":    scriptrt.MakeStarValue("NICo machine ID", c.MachineID),
		"hostname":      scriptrt.MakeStarValue("Machine hostname", c.Hostname),
		"data_hall":     scriptrt.MakeStarValue("Source data hall label", c.DataHall),
		"site_id":       scriptrt.MakeStarValue("Site UUID", c.SiteID),
		"tenant_id":     scriptrt.MakeStarValue("Tenant UUID", c.TenantID),
		"instance_id":   scriptrt.MakeStarValue("Attached instance UUID", c.InstanceID),
		"target_vpc_id": scriptrt.MakeStarValue("Tenant VPC UUID to peer with", c.TargetVPCID),
		"subnet_id":     scriptrt.MakeStarValue("Subnet UUID used to resolve the target VPC", c.SubnetID),
		"ip_addresses":  scriptrt.MakeStarValue("Interface IP addresses on the attached instance", c.IPAddresses),
		"interfaces":    scriptrt.MakeStarValue("Attached instance interfaces", instanceInterfacesAsStarValues(c.Interfaces)),
		"machine":       scriptrt.MakeStarValue("Resolved NICo machine", c.Machine),
		"instance":      scriptrt.MakeStarValue("Resolved NICo instance", c.Instance),
		"subnet":        scriptrt.MakeStarValue("Subnet used to resolve the target VPC", c.Subnet),
		"target_vpc":    scriptrt.MakeStarValue("Target tenant VPC when looked up", c.TargetVPC),
	}
}

// ResolveMachineNetworkContextResult contains the resolved network context for a machine.
type ResolveMachineNetworkContextResult struct {
	Success bool                   `json:"success"`
	Error   string                 `json:"error,omitempty"`
	Cluster string                 `json:"cluster,omitempty"`
	Context *MachineNetworkContext `json:"context,omitempty"`
}

func (r *ResolveMachineNetworkContextResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"context": scriptrt.MakeStarValue("Resolved machine network context", r.Context),
	}
}

// ResolveBreakfixNetworkContextArgs identifies the shared break-fix network for a site.
type ResolveBreakfixNetworkContextArgs struct {
	SiteID           string `json:"site_id"`
	DataHall         string `json:"data_hall,omitempty"`
	MaestroVPCID     string `json:"maestro_vpc_id,omitempty"`
	MaestroVPCQuery  string `json:"maestro_vpc_query,omitempty"`
	BreakfixVPCID    string `json:"breakfix_vpc_id,omitempty"`
	BreakfixVPCQuery string `json:"breakfix_vpc_query,omitempty"`
}

// BreakfixNetworkContext contains the Remediation Orchestrator and Break-Fix VPC pair for one site.
type BreakfixNetworkContext struct {
	DataHall      string `json:"data_hall,omitempty"`
	SiteID        string `json:"site_id"`
	MaestroVPCID  string `json:"maestro_vpc_id"`
	BreakfixVPCID string `json:"breakfix_vpc_id"`
	MaestroVPC    *VPC   `json:"maestro_vpc"`
	BreakfixVPC   *VPC   `json:"breakfix_vpc"`
}

func (c *BreakfixNetworkContext) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"data_hall":       scriptrt.MakeStarValue("Source data hall label", c.DataHall),
		"site_id":         scriptrt.MakeStarValue("Site UUID", c.SiteID),
		"maestro_vpc_id":  scriptrt.MakeStarValue("Maestro VPC UUID", c.MaestroVPCID),
		"breakfix_vpc_id": scriptrt.MakeStarValue("Break-Fix VPC UUID", c.BreakfixVPCID),
		"maestro_vpc":     scriptrt.MakeStarValue("Resolved Maestro VPC", c.MaestroVPC),
		"breakfix_vpc":    scriptrt.MakeStarValue("Resolved Break-Fix VPC", c.BreakfixVPC),
	}
}

// ResolveBreakfixNetworkContextResult contains the shared VPC context for a site.
type ResolveBreakfixNetworkContextResult struct {
	Success bool                    `json:"success"`
	Error   string                  `json:"error,omitempty"`
	Cluster string                  `json:"cluster,omitempty"`
	Context *BreakfixNetworkContext `json:"context,omitempty"`
}

func (r *ResolveBreakfixNetworkContextResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"context": scriptrt.MakeStarValue("Resolved break-fix network context", r.Context),
	}
}

// ListVPCsArgs filters NICo VPCs within one site.
type ListVPCsArgs struct {
	SiteID   string `json:"site_id"`
	Query    string `json:"query,omitempty"`
	Status   string `json:"status,omitempty"`
	DataHall string `json:"data_hall,omitempty"`
}

// ListVPCsResult contains VPCs returned by one NICo data hall.
type ListVPCsResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
	Cluster string `json:"cluster,omitempty"`
	VPCs    []*VPC `json:"vpcs,omitempty"`
	Count   int    `json:"count"`
}

func (r *ListVPCsResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"vpcs":    scriptrt.MakeStarValue("VPCs returned by NICo", vpcsAsStarValues(r.VPCs)),
		"count":   scriptrt.MakeStarValue("Number of VPCs returned", r.Count),
	}
}

// CreateVPCPeeringArgs identifies the VPCs and site for a new peering.
type CreateVPCPeeringArgs struct {
	VPC1ID   string `json:"vpc1_id"`
	VPC2ID   string `json:"vpc2_id"`
	SiteID   string `json:"site_id"`
	DataHall string `json:"data_hall,omitempty"`
}

// CreateVPCPeeringResult contains the peering accepted by NICo.
type CreateVPCPeeringResult struct {
	Success bool        `json:"success"`
	Error   string      `json:"error,omitempty"`
	Cluster string      `json:"cluster,omitempty"`
	Peering *VPCPeering `json:"peering,omitempty"`
}

func (r *CreateVPCPeeringResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"peering": scriptrt.MakeStarValue("The NICo VPC peering", r.Peering),
	}
}

// ListVPCPeeringsArgs filters NICo VPC peerings within one site.
type ListVPCPeeringsArgs struct {
	SiteID   string `json:"site_id"`
	DataHall string `json:"data_hall,omitempty"`
}

// ListVPCPeeringsResult contains peerings returned by one NICo data hall.
type ListVPCPeeringsResult struct {
	Success  bool          `json:"success"`
	Error    string        `json:"error,omitempty"`
	Cluster  string        `json:"cluster,omitempty"`
	Peerings []*VPCPeering `json:"peerings,omitempty"`
	Count    int           `json:"count"`
}

func (r *ListVPCPeeringsResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":  scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":    scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":  scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"peerings": scriptrt.MakeStarValue("VPC peerings returned by NICo", peeringsAsStarValues(r.Peerings)),
		"count":    scriptrt.MakeStarValue("Number of peerings returned", r.Count),
	}
}

// GetVPCPeeringArgs identifies a NICo VPC peering on one named data hall.
type GetVPCPeeringArgs struct {
	PeeringID string `json:"peering_id"`
	DataHall  string `json:"data_hall,omitempty"`
}

// GetVPCPeeringResult contains a NICo VPC peering lookup result.
type GetVPCPeeringResult struct {
	Success bool        `json:"success"`
	Error   string      `json:"error,omitempty"`
	Cluster string      `json:"cluster,omitempty"`
	Peering *VPCPeering `json:"peering,omitempty"`
}

func (r *GetVPCPeeringResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"peering": scriptrt.MakeStarValue("The NICo VPC peering", r.Peering),
	}
}

// DeleteVPCPeeringArgs identifies a NICo VPC peering to delete.
type DeleteVPCPeeringArgs struct {
	PeeringID string `json:"peering_id"`
	DataHall  string `json:"data_hall,omitempty"`
}

// DeleteVPCPeeringResult records a NICo VPC peering deletion request.
type DeleteVPCPeeringResult struct {
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	PeeringID string `json:"peering_id"`
}

func (r *DeleteVPCPeeringResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"peering_id": scriptrt.MakeStarValue("Deleted NICo VPC peering ID", r.PeeringID),
	}
}

// EnsureVPCPeeringArgs identifies a VPC pair that should be peered.
type EnsureVPCPeeringArgs struct {
	VPC1ID          string `json:"vpc1_id"`
	VPC2ID          string `json:"vpc2_id"`
	SiteID          string `json:"site_id"`
	DataHall        string `json:"data_hall,omitempty"`
	MaxWaitAttempts int    `json:"max_wait_attempts,omitempty"`
}

// EnsureVPCPeeringResult reports the peering selected by the idempotent manager.
type EnsureVPCPeeringResult struct {
	Success   bool        `json:"success"`
	Error     string      `json:"error,omitempty"`
	Cluster   string      `json:"cluster,omitempty"`
	PeeringID string      `json:"peering_id,omitempty"`
	Peering   *VPCPeering `json:"peering,omitempty"`
	Ready     bool        `json:"ready"`
	Reused    bool        `json:"reused"`
	Created   bool        `json:"created"`
	Attempts  int         `json:"attempts"`
}

func (r *EnsureVPCPeeringResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the peering is Ready", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if the peering is not Ready", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"peering_id": scriptrt.MakeStarValue("Selected NICo VPC peering ID", r.PeeringID),
		"peering":    scriptrt.MakeStarValue("Selected NICo VPC peering", r.Peering),
		"ready":      scriptrt.MakeStarValue("Whether NICo reports the peering as Ready", r.Ready),
		"reused":     scriptrt.MakeStarValue("Whether an existing peering was reused", r.Reused),
		"created":    scriptrt.MakeStarValue("Whether this call created the peering", r.Created),
		"attempts":   scriptrt.MakeStarValue("Number of bounded readiness checks", r.Attempts),
	}
}

func (i *InstanceInterface) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":            scriptrt.MakeStarValue("Interface UUID", i.ID),
		"instance_id":   scriptrt.MakeStarValue("Owning instance UUID", i.InstanceID),
		"subnet_id":     scriptrt.MakeStarValue("Attached subnet UUID", i.SubnetID),
		"vpc_prefix_id": scriptrt.MakeStarValue("Attached VPC prefix UUID", i.VPCPrefixID),
		"mac_address":   scriptrt.MakeStarValue("Interface MAC address", i.MACAddress),
		"ip_addresses":  scriptrt.MakeStarValue("Assigned IP addresses", i.IPAddresses),
		"is_physical":   scriptrt.MakeStarValue("Whether the interface is physical", i.IsPhysical),
		"status":        scriptrt.MakeStarValue("Interface lifecycle status", i.Status),
	}
}

func (v *VPC) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":                         scriptrt.MakeStarValue("VPC UUID", v.ID),
		"name":                       scriptrt.MakeStarValue("VPC name", v.Name),
		"status":                     scriptrt.MakeStarValue("VPC lifecycle status", v.Status),
		"org":                        scriptrt.MakeStarValue("Owning NGC organization", v.Org),
		"site_id":                    scriptrt.MakeStarValue("Site UUID", v.SiteID),
		"tenant_id":                  scriptrt.MakeStarValue("Tenant UUID", v.TenantID),
		"infrastructure_provider_id": scriptrt.MakeStarValue("Infrastructure provider UUID", v.InfrastructureProviderID),
		"labels":                     scriptrt.MakeStarValue("VPC labels", v.Labels),
		"routing_profile":            scriptrt.MakeStarValue("VPC routing profile", v.RoutingProfile),
	}
}

func (s *Subnet) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":            scriptrt.MakeStarValue("Subnet UUID", s.ID),
		"name":          scriptrt.MakeStarValue("Subnet name", s.Name),
		"status":        scriptrt.MakeStarValue("Subnet lifecycle status", s.Status),
		"site_id":       scriptrt.MakeStarValue("Site UUID", s.SiteID),
		"vpc_id":        scriptrt.MakeStarValue("Owning VPC UUID", s.VPCID),
		"ipv4_prefix":   scriptrt.MakeStarValue("IPv4 prefix", s.IPv4Prefix),
		"ipv4_gateway":  scriptrt.MakeStarValue("IPv4 gateway", s.IPv4Gateway),
		"ipv6_prefix":   scriptrt.MakeStarValue("IPv6 prefix", s.IPv6Prefix),
		"ipv6_gateway":  scriptrt.MakeStarValue("IPv6 gateway", s.IPv6Gateway),
		"prefix_length": scriptrt.MakeStarValue("Network prefix length", s.PrefixLength),
		"routing_type":  scriptrt.MakeStarValue("Subnet routing type", s.RoutingType),
	}
}

func (p *VPCPeering) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":              scriptrt.MakeStarValue("VPC peering UUID", p.ID),
		"vpc1_id":         scriptrt.MakeStarValue("First VPC UUID", p.VPC1ID),
		"vpc1":            scriptrt.MakeStarValue("First VPC when expanded", p.VPC1),
		"vpc2_id":         scriptrt.MakeStarValue("Second VPC UUID", p.VPC2ID),
		"vpc2":            scriptrt.MakeStarValue("Second VPC when expanded", p.VPC2),
		"site_id":         scriptrt.MakeStarValue("Site UUID", p.SiteID),
		"is_multi_tenant": scriptrt.MakeStarValue("Whether the peering crosses tenant boundaries", p.IsMultiTenant),
		"status":          scriptrt.MakeStarValue("VPC peering lifecycle status", p.Status),
		"created":         scriptrt.MakeStarValue("Creation timestamp", p.Created),
		"updated":         scriptrt.MakeStarValue("Last update timestamp", p.Updated),
	}
}

func vpcsAsStarValues(vpcs []*VPC) []interface{} {
	values := make([]interface{}, len(vpcs))
	for i, vpc := range vpcs {
		values[i] = vpc
	}
	return values
}

func instancesAsStarValues(instances []*Instance) []interface{} {
	values := make([]interface{}, len(instances))
	for i, instance := range instances {
		values[i] = instance
	}
	return values
}

func instanceInterfacesAsStarValues(interfaces []InstanceInterface) []interface{} {
	values := make([]interface{}, len(interfaces))
	for i := range interfaces {
		values[i] = &interfaces[i]
	}
	return values
}

func peeringsAsStarValues(peerings []*VPCPeering) []interface{} {
	values := make([]interface{}, len(peerings))
	for i, peering := range peerings {
		values[i] = peering
	}
	return values
}
