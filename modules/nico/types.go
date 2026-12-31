// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

const (
	vpcNameMinLength = 2
	vpcNameMaxLength = 256
	vpcMaxLabelCount = 10
)

// Machine is the projection of a NICo machine; the full
// /v2/org/<org>/nico/machine response has more fields than we model here.
type Machine struct {
	ID                  string            `json:"id"`
	Hostname            string            `json:"hostname"`
	Status              string            `json:"status"`
	IsUsableByTenant    bool              `json:"isUsableByTenant"`
	ProductName         string            `json:"productName,omitempty"`
	SerialNumber        string            `json:"serialNumber,omitempty"`
	SiteID              string            `json:"siteId,omitempty"`
	TenantID            string            `json:"tenantId,omitempty"`
	Tenant              *TenantSummary    `json:"tenant,omitempty"`
	InstanceID          string            `json:"instanceId,omitempty"`
	Instance            *Instance         `json:"instance,omitempty"`
	Health              *Health           `json:"health,omitempty"`
	Labels              map[string]string `json:"labels,omitempty"`
	MachineCapabilities []Capability      `json:"machineCapabilities,omitempty"`
	// DataHall is set by the module after retrieval to identify which
	// data hall cluster this machine belongs to.
	DataHall string `json:"dataHall,omitempty"`
}

// TenantSummary links the REST tenant UUID to Core's organization identity.
type TenantSummary struct {
	Org string `json:"org"`
}

// Instance status as NICo reports it on the object. Ready means provisioned
// and usable.
const (
	InstanceStatusPending      = "Pending"
	InstanceStatusProvisioning = "Provisioning"
	InstanceStatusConfiguring  = "Configuring"
	InstanceStatusReady        = "Ready"
	InstanceStatusUpdating     = "Updating"
	InstanceStatusRebooting    = "Rebooting"
	InstanceStatusRepairing    = "Repairing"
	InstanceStatusTerminating  = "Terminating"
	InstanceStatusError        = "Error"
)

func validInstanceStatus(status string) bool {
	switch status {
	case InstanceStatusPending, InstanceStatusProvisioning, InstanceStatusConfiguring,
		InstanceStatusReady, InstanceStatusUpdating, InstanceStatusRebooting,
		InstanceStatusRepairing, InstanceStatusTerminating, InstanceStatusError:
		return true
	}
	return false
}

// Instance is the nested .instance block; nil when no tenant instance attached.
type Instance struct {
	ID                string              `json:"id,omitempty"`
	Name              string              `json:"name,omitempty"`
	Status            string              `json:"status,omitempty"`
	TenantID          string              `json:"tenantId,omitempty"`
	SiteID            string              `json:"siteId,omitempty"`
	MachineID         string              `json:"machineId,omitempty"`
	Machine           *Machine            `json:"machine,omitempty"`
	VPCID             string              `json:"vpcId,omitempty"`
	OperatingSystemID string              `json:"operatingSystemId,omitempty"`
	SecondaryVPCIDs   []string            `json:"secondaryVpcIds,omitempty"`
	Interfaces        []InstanceInterface `json:"interfaces,omitempty"`
	Labels            map[string]string   `json:"labels,omitempty"`
	IsUpdatePending   bool                `json:"isUpdatePending,omitempty"`
}

// InstanceInterface is a NICo instance interface projection.
type InstanceInterface struct {
	ID          string `json:"id,omitempty"`
	InstanceID  string `json:"instanceId,omitempty"`
	SubnetID    string `json:"subnetId,omitempty"`
	VPCPrefixID string `json:"vpcPrefixId,omitempty"`
	// VPCID is the VPC the controller selected a prefix from; NICo leaves it
	// empty when the caller picked the network explicitly via subnetId or
	// vpcPrefixId.
	VPCID       string   `json:"vpcId,omitempty"`
	MACAddress  string   `json:"macAddress,omitempty"`
	IPAddresses []string `json:"ipAddresses,omitempty"`
	// IPPrefixes can hold an IPv6 prefix when there is no fixed IPv6 address.
	IPPrefixes []string `json:"ipPrefixes,omitempty"`
	IsPhysical bool     `json:"isPhysical,omitempty"`
	Status     string   `json:"status,omitempty"`
}

// VPC is a NICo VPC projection used by break-fix context resolution.
type VPC struct {
	ID                       string            `json:"id"`
	Name                     string            `json:"name"`
	Description              string            `json:"description,omitempty"`
	Status                   string            `json:"status"`
	Updated                  string            `json:"updated,omitempty"`
	Org                      string            `json:"org,omitempty"`
	SiteID                   string            `json:"siteId,omitempty"`
	TenantID                 string            `json:"tenantId,omitempty"`
	InfrastructureProviderID string            `json:"infrastructureProviderId,omitempty"`
	Labels                   map[string]string `json:"labels,omitempty"`
	RoutingProfile           string            `json:"routingProfile,omitempty"`
}

// VPCCreateRequest is the NICo REST payload for creating a VPC.
type VPCCreateRequest struct {
	ID          string            `json:"id,omitempty"`
	Name        string            `json:"name"`
	SiteID      string            `json:"siteId"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// Validate verifies the Create VPC fields that NICo validates synchronously.
func (r VPCCreateRequest) Validate() error {
	nameLength := utf8.RuneCountInString(strings.TrimSpace(r.Name))
	if nameLength < vpcNameMinLength || nameLength > vpcNameMaxLength {
		return fmt.Errorf("name must contain between %d and %d characters", vpcNameMinLength, vpcNameMaxLength)
	}
	if _, err := uuid.Parse(r.SiteID); err != nil {
		return fmt.Errorf("site_id must be a UUID: %w", err)
	}
	if r.ID != "" {
		if _, err := uuid.Parse(r.ID); err != nil {
			return fmt.Errorf("id must be a UUID: %w", err)
		}
	}
	if len(r.Labels) > vpcMaxLabelCount {
		return fmt.Errorf("labels must contain at most %d entries", vpcMaxLabelCount)
	}
	return nil
}

// Subnet is a NICo subnet projection used to resolve a subnet back to its VPC.
type Subnet struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	SiteID       string `json:"siteId,omitempty"`
	VPCID        string `json:"vpcId,omitempty"`
	IPv4Prefix   string `json:"ipv4Prefix,omitempty"`
	IPv4Gateway  string `json:"ipv4Gateway,omitempty"`
	IPv6Prefix   string `json:"ipv6Prefix,omitempty"`
	IPv6Gateway  string `json:"ipv6Gateway,omitempty"`
	PrefixLength int    `json:"prefixLength,omitempty"`
	RoutingType  string `json:"routingType,omitempty"`
}

// VPCFilter controls list-vpc calls.
type VPCFilter struct {
	SiteID           string
	Query            string
	Status           string
	IncludeRelations []string
	PageNumber       int
	PageSize         int
}

// InstanceFilter controls list-instance calls.
type InstanceFilter struct {
	VPCID            string
	SiteID           string
	Status           string
	IncludeRelations []string
	PageNumber       int
	PageSize         int
}

// VPCPeeringCreateRequest is the NICo REST request body for creating a peering.
type VPCPeeringCreateRequest struct {
	VPC1ID string `json:"vpc1Id"`
	VPC2ID string `json:"vpc2Id"`
	SiteID string `json:"siteId"`
}

// VPCPeering is a NICo VPC peering projection.
type VPCPeering struct {
	ID            string `json:"id"`
	VPC1ID        string `json:"vpc1Id"`
	VPC1          *VPC   `json:"vpc1,omitempty"`
	VPC2ID        string `json:"vpc2Id"`
	VPC2          *VPC   `json:"vpc2,omitempty"`
	SiteID        string `json:"siteId,omitempty"`
	IsMultiTenant bool   `json:"isMultiTenant"`
	Status        string `json:"status"`
	Created       string `json:"created,omitempty"`
	Updated       string `json:"updated,omitempty"`
}

const (
	// VPCPeeringStatusCreating means NICo has accepted the peering request.
	VPCPeeringStatusCreating = "Creating"
	// VPCPeeringStatusPending means NICo is still converging the peering.
	VPCPeeringStatusPending = "Pending"
	// VPCPeeringStatusReady means the peering is usable for repair traffic.
	VPCPeeringStatusReady = "Ready"
	// VPCPeeringStatusDeleting means the peering teardown has been accepted.
	VPCPeeringStatusDeleting = "Deleting"
	// VPCPeeringStatusFailed means NICo failed to create or update the peering.
	VPCPeeringStatusFailed = "Failed"
	// VPCPeeringStatusError means NICo reported a terminal peering error.
	VPCPeeringStatusError = "Error"
)

// Operating system definition status as NICo reports it on the object.
const (
	OperatingSystemStatusPending      = "Pending"
	OperatingSystemStatusProvisioning = "Provisioning"
	OperatingSystemStatusSyncing      = "Syncing"
	OperatingSystemStatusReady        = "Ready"
	OperatingSystemStatusError        = "Error"
	OperatingSystemStatusDeactivated  = "Deactivated"
)

// Sync status of an operating system on one site, from its siteAssociations
// entry. Synced is the only state an instance can boot from.
const (
	OperatingSystemSiteStatusSynced   = "Synced"
	OperatingSystemSiteStatusSyncing  = "Syncing"
	OperatingSystemSiteStatusError    = "Error"
	OperatingSystemSiteStatusDeleting = "Deleting"
)

// OperatingSystemType is a definition type the NICo REST API lists. An Image
// definition is a disk image the site copies onto the node; an iPXE
// definition is a boot script the node runs on its first boot. A TemplatedIpxe
// definition references an iPXE template defined on the NICo side by id,
// with parameters and artifacts; the API marks raw iPXE scripts deprecated
// in its favour, and the reconciler does not create one yet. Empty stands for
// no type where the API treats the parameter as optional, such as the
// listing filter.
type OperatingSystemType string

const (
	OperatingSystemTypeImage         OperatingSystemType = "Image"
	OperatingSystemTypeIPXE          OperatingSystemType = "iPXE"
	OperatingSystemTypeTemplatedIPXE OperatingSystemType = "TemplatedIpxe"
)

// validate accepts the three types the REST API knows, or empty for no
// filter. NICo answers an unknown type with a 400 whose body names nothing,
// so the mistake is named here instead.
func (t OperatingSystemType) validate() error {
	switch t {
	case "", OperatingSystemTypeImage, OperatingSystemTypeIPXE, OperatingSystemTypeTemplatedIPXE:
		return nil
	}
	return fmt.Errorf("operating system type %q must be empty, %s, %s or %s", string(t), OperatingSystemTypeImage, OperatingSystemTypeIPXE, OperatingSystemTypeTemplatedIPXE)
}

// MatchesVPCPair returns true when the peering connects the two VPC IDs in either order.
func (p *VPCPeering) MatchesVPCPair(vpcAID, vpcBID string) bool {
	if p == nil || vpcAID == "" || vpcBID == "" {
		return false
	}
	return (p.VPC1ID == vpcAID && p.VPC2ID == vpcBID) ||
		(p.VPC1ID == vpcBID && p.VPC2ID == vpcAID)
}

// IsReady returns true when NICo reports the peering is usable.
func (p *VPCPeering) IsReady() bool {
	return p != nil && p.Status == VPCPeeringStatusReady
}

// IsInProgress returns true while NICo is converging or deleting the peering.
func (p *VPCPeering) IsInProgress() bool {
	if p == nil {
		return false
	}
	switch p.Status {
	case VPCPeeringStatusCreating, VPCPeeringStatusPending, VPCPeeringStatusDeleting:
		return true
	default:
		return false
	}
}

// IsTerminalFailure returns true when NICo reports a peering state that cannot become ready without a new action.
func (p *VPCPeering) IsTerminalFailure() bool {
	if p == nil {
		return false
	}
	switch p.Status {
	case VPCPeeringStatusFailed, VPCPeeringStatusError:
		return true
	default:
		return false
	}
}

// FindVPCPeeringByVPCPair returns the first peering that connects the two VPCs for the requested site.
func FindVPCPeeringByVPCPair(peerings []*VPCPeering, siteID, vpcAID, vpcBID string) *VPCPeering {
	for _, peering := range peerings {
		if peering == nil || !peering.MatchesVPCPair(vpcAID, vpcBID) {
			continue
		}
		if siteID != "" && peering.SiteID != "" && peering.SiteID != siteID {
			continue
		}
		return peering
	}
	return nil
}

// VPCPeeringFilter controls list-vpc-peering calls.
type VPCPeeringFilter struct {
	SiteID           string
	IsMultiTenant    *bool
	IncludeRelations []string
	PageNumber       int
	PageSize         int
}

// Health is the nested .health block emitted by a Carbide health probe:
// a source label (e.g. "carbide-hw-health"), a successes_count, and an alerts array.
type Health struct {
	Source         string   `json:"source,omitempty"`
	SuccessesCount int      `json:"successes_count,omitempty"`
	Alerts         []*Alert `json:"alerts,omitempty"`
}

func (h *Health) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"source":          scriptrt.MakeStarValue("Health source (e.g. aggregate-host-health)", h.Source),
		"successes_count": scriptrt.MakeStarValue("Number of recent health check successes", h.SuccessesCount),
		"alerts":          scriptrt.MakeStarValue("Current health alerts", h.Alerts),
	}
}

// Alert is one entry of Health.Alerts: a stable id (e.g. "boot-loop"),
// an optional target, a human-readable message, and a classifications list.
// The health report endpoint returns this same shape.
type Alert struct {
	ID              string   `json:"id"`
	Target          string   `json:"target,omitempty"`
	Message         string   `json:"message,omitempty"`
	Classifications []string `json:"classifications,omitempty"`
}

func (a *Alert) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":              scriptrt.MakeStarValue("Alert ID (PoweredOff, BmcSensor, HostUpdateInProgress, ...)", a.ID),
		"target":          scriptrt.MakeStarValue("Alert target (interface name, BMC IP, ...)", a.Target),
		"message":         scriptrt.MakeStarValue("Human-readable alert message", a.Message),
		"classifications": scriptrt.MakeStarValue("Routing hints (e.g. PreventAllocations)", a.Classifications),
	}
}

// Capability is a single .machineCapabilities[] entry, e.g. {type:"GPU", count:8}.
type Capability struct {
	Type  string `json:"type"`
	Count int    `json:"count,omitempty"`
}

func (c *Capability) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"type":  scriptrt.MakeStarValue("Capability type (GPU, NIC, ...)", c.Type),
		"count": scriptrt.MakeStarValue("Number of this capability", c.Count),
	}
}

// Attrs makes Machine printable in the Starlark REPL; nested structs have
// their own Attrs, so users can write m.health.alerts[0].id directly.
func (m *Machine) Attrs() scriptrt.StarDict {
	tenantOrg := ""
	if m.Tenant != nil {
		tenantOrg = m.Tenant.Org
	}
	alerts := alertsAsStarValue(m.Health)
	caps := make([]interface{}, len(m.MachineCapabilities))
	for i := range m.MachineCapabilities {
		caps[i] = &m.MachineCapabilities[i]
	}
	return scriptrt.StarDict{
		"id":            scriptrt.MakeStarValue("NICo machine ID (UUID-ish)", m.ID),
		"hostname":      scriptrt.MakeStarValue("Carbide hostname (often IP-like)", m.Hostname),
		"status":        scriptrt.MakeStarValue("Lifecycle status (Ready, InUse, Error, ...)", m.Status),
		"usable":        scriptrt.MakeStarValue("Allocatable per NICo (isUsableByTenant)", m.IsUsableByTenant),
		"product_name":  scriptrt.MakeStarValue("Hardware product name", m.ProductName),
		"serial_number": scriptrt.MakeStarValue("Hardware serial number", m.SerialNumber),
		"site_id":       scriptrt.MakeStarValue("Site UUID", m.SiteID),
		"tenant_id":     scriptrt.MakeStarValue("Tenant UUID", m.TenantID),
		"tenant_org":    scriptrt.MakeStarValue("Tenant organization from REST tenant metadata", tenantOrg),
		"data_hall":     scriptrt.MakeStarValue("Data hall cluster label", m.DataHall),
		"instance_id":   scriptrt.MakeStarValue("Attached instance UUID (empty if unallocated)", m.InstanceID),
		"instance":      scriptrt.MakeStarValue("Attached instance block (or None)", m.Instance),
		"health":        scriptrt.MakeStarValue("Health source + alerts", m.Health),
		"labels":        scriptrt.MakeStarValue("Machine labels", m.Labels),
		"alerts":        scriptrt.MakeStarValue("Convenience: m.health.alerts flattened (empty list if no health)", alerts),
		"capabilities":  scriptrt.MakeStarValue("machineCapabilities[] (e.g. {type:'GPU', count:8})", caps),
	}
}

func alertsAsStarValue(h *Health) []*Alert {
	if h == nil {
		return []*Alert{}
	}
	return h.Alerts
}

func (i *Instance) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":                scriptrt.MakeStarValue("Instance UUID", i.ID),
		"name":              scriptrt.MakeStarValue("Instance name", i.Name),
		"status":            scriptrt.MakeStarValue("Instance lifecycle status (Ready, ...)", i.Status),
		"tenant_id":         scriptrt.MakeStarValue("Tenant UUID", i.TenantID),
		"site_id":           scriptrt.MakeStarValue("Site UUID", i.SiteID),
		"machine_id":        scriptrt.MakeStarValue("Attached machine ID", i.MachineID),
		"machine":           scriptrt.MakeStarValue("Attached machine block when the Machine relation is expanded (or None)", i.Machine),
		"vpc_id":            scriptrt.MakeStarValue("Primary VPC UUID", i.VPCID),
		"secondary_vpc_ids": scriptrt.MakeStarValue("Secondary VPC UUIDs", i.SecondaryVPCIDs),
		"interfaces":        scriptrt.MakeStarValue("Attached network interfaces", instanceInterfacesAsStarValues(i.Interfaces)),
		"labels":            scriptrt.MakeStarValue("Instance labels", i.Labels),
		"is_update_pending": scriptrt.MakeStarValue("Whether NICo reports pending updates for this Instance", i.IsUpdatePending),
	}
}

// ListMachinesArgs names the connection to list and carries the caller's
// optional NICo site filter; the two are independent.
type ListMachinesArgs struct {
	DataHall string `json:"data_hall"`
	SiteID   string `json:"site_id,omitempty"`
}

type ListMachinesResult struct {
	Success        bool       `json:"success"`
	PartialFailure bool       `json:"partial_failure,omitempty"`
	Error          string     `json:"error,omitempty"`
	Cluster        string     `json:"cluster,omitempty"`
	Machines       []*Machine `json:"machines,omitempty"`
	Count          int        `json:"count"`
}

func (r *ListMachinesResult) Attrs() scriptrt.StarDict {
	machines := make([]interface{}, len(r.Machines))
	for i, m := range r.Machines {
		machines[i] = m
	}
	return scriptrt.StarDict{
		"success":         scriptrt.MakeStarValue("Whether the call to the named data hall succeeded", r.Success),
		"partial_failure": scriptrt.MakeStarValue("Retained for compatibility; always false because a call lists exactly one data hall", r.PartialFailure),
		"error":           scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":         scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machines":        scriptrt.MakeStarValue("Machines returned by NICo", machines),
		"count":           scriptrt.MakeStarValue("len(machines)", r.Count),
	}
}

type GetMachineArgs struct {
	MachineID string `json:"machine_id"`
	DataHall  string `json:"data_hall,omitempty"`
}

type GetMachineResult struct {
	Success bool     `json:"success"`
	Error   string   `json:"error,omitempty"`
	Cluster string   `json:"cluster,omitempty"`
	Machine *Machine `json:"machine,omitempty"`
}

func (r *GetMachineResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machine": scriptrt.MakeStarValue("The machine object", r.Machine),
	}
}

type HealthOverrideAddArgs struct {
	MachineID string `json:"machine_id"`
	Template  string `json:"template"`
	DataHall  string `json:"data_hall,omitempty"`
}

type HealthOverrideAddResult struct {
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	Template  string `json:"template,omitempty"`
}

func (r *HealthOverrideAddResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machine_id": scriptrt.MakeStarValue("Target machine id", r.MachineID),
		"template":   scriptrt.MakeStarValue("Template name applied", r.Template),
	}
}

type HealthOverrideRemoveArgs struct {
	MachineID string `json:"machine_id"`
	Template  string `json:"template"`
	DataHall  string `json:"data_hall,omitempty"`
}

type HealthOverrideRemoveResult struct {
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	Template  string `json:"template,omitempty"`
}

func (r *HealthOverrideRemoveResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machine_id": scriptrt.MakeStarValue("Target machine id", r.MachineID),
		"template":   scriptrt.MakeStarValue("Template name removed", r.Template),
	}
}

type DpuReprovisionRestartArgs struct {
	MachineID                   string `json:"machine_id"`
	DpuMachineID                string `json:"dpu_machine_id"`
	SiteID                      string `json:"site_id,omitempty"`
	ExpectedInstanceID          string `json:"expected_instance_id,omitempty"`
	ExpectedTenantID            string `json:"expected_tenant_id,omitempty"`
	AcknowledgeAttachedInstance bool   `json:"acknowledge_attached_instance"`
	DataHall                    string `json:"data_hall,omitempty"`
}

type DpuReprovisionRestartResult struct {
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
}

func (r *DpuReprovisionRestartResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machine_id": scriptrt.MakeStarValue("Target machine id", r.MachineID),
	}
}

// SetMaintenanceArgs is the input for the set/clear maintenance activity. Enable
// controls direction: true puts the machine into maintenance, false takes it
// out. Message is the maintenance reason (5-256 chars, typically a ticket URL)
// and is required when Enable is true.
type SetMaintenanceArgs struct {
	MachineID string `json:"machine_id"`
	Enable    bool   `json:"enable"`
	Message   string `json:"message,omitempty"`
	DataHall  string `json:"data_hall,omitempty"`
}

type SetMaintenanceResult struct {
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	Enabled   bool   `json:"enabled"`
	Message   string `json:"message,omitempty"`
}

func (r *SetMaintenanceResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machine_id": scriptrt.MakeStarValue("Target machine id", r.MachineID),
		"enabled":    scriptrt.MakeStarValue("True if maintenance was enabled, false if cleared", r.Enabled),
		"message":    scriptrt.MakeStarValue("Maintenance reason applied (only set on enable)", r.Message),
	}
}

type StatusHistoryArgs struct {
	MachineID string `json:"machine_id"`
	Limit     int    `json:"limit"`
	DataHall  string `json:"data_hall,omitempty"`
}

type StatusHistoryResult struct {
	Success   bool           `json:"success"`
	Error     string         `json:"error,omitempty"`
	Cluster   string         `json:"cluster,omitempty"`
	MachineID string         `json:"machine_id,omitempty"`
	Entries   []*StatusEntry `json:"entries,omitempty"`
	Count     int            `json:"count"`
}

func (r *StatusHistoryResult) Attrs() scriptrt.StarDict {
	entries := make([]interface{}, len(r.Entries))
	for i, e := range r.Entries {
		entries[i] = e
	}
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machine_id": scriptrt.MakeStarValue("Queried machine id", r.MachineID),
		"entries":    scriptrt.MakeStarValue("Time-ordered status transitions", entries),
		"count":      scriptrt.MakeStarValue("len(entries)", r.Count),
	}
}

type StatusEntry struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Created string `json:"created"`
	Updated string `json:"updated"`
}

func (e *StatusEntry) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"status":  scriptrt.MakeStarValue("Machine status at this point (Ready, Error, Initializing, ...)", e.Status),
		"message": scriptrt.MakeStarValue("Human-readable description of the transition", e.Message),
		"created": scriptrt.MakeStarValue("ISO-8601 timestamp when this state was first entered", e.Created),
		"updated": scriptrt.MakeStarValue("ISO-8601 timestamp when this state was last refreshed", e.Updated),
	}
}

// MachinePowerControlRequest is the body for PATCH nico/machine/{id}/power.
// AcknowledgeAttachedInstance must be true to act on a machine that has a
// tenant instance attached (i.e. InUse).
type MachinePowerControlRequest struct {
	Action                      string `json:"action"`
	AcknowledgeAttachedInstance bool   `json:"acknowledgeAttachedInstance"`
}

// MachineHealthReportEntryRequest is the body for PUT
// nico/machine/{id}/health-report (add/update a health report override).
type MachineHealthReportEntryRequest struct {
	Source string                    `json:"source"`
	Mode   string                    `json:"mode"`
	Alerts []MachineHealthProbeAlert `json:"alerts,omitempty"`
}

// MachineHealthProbeAlert is a single failed-probe alert in a health report
// override.
type MachineHealthProbeAlert struct {
	ID              string   `json:"id"`
	Message         string   `json:"message"`
	Classifications []string `json:"classifications,omitempty"`
}

// BMCResetRequest is the body for PATCH nico/machine/{id}/bmc/reset.
type BMCResetRequest struct {
	UseIpmiTool                 bool `json:"useIpmiTool,omitempty"`
	AcknowledgeAttachedInstance bool `json:"acknowledgeAttachedInstance,omitempty"`
}

// DpuReprovisionRequest is the body for PATCH nico/machine/{id}/dpu/reprovision.
// Mode is required: "Set" starts reprovisioning, "Clear" removes a pending
// request, "Restart" restarts DPUs that already have a request (host machine
// id only).
//
// UpdateFirmware is a deprecated compatibility field; NICo verifies and
// updates firmware against its configured baseline during every reprovision.
// There is no client-supplied initiator: the NICo REST handler sets it.
type DpuReprovisionRequest struct {
	Mode                        string `json:"mode"`
	UpdateFirmware              bool   `json:"updateFirmware,omitempty"`
	AcknowledgeAttachedInstance bool   `json:"acknowledgeAttachedInstance,omitempty"`
}

// MachineMaintenanceUpdateRequest is the body for PATCH nico/machine/{id} to
// enable or disable maintenance mode. SetMaintenanceMode is a pointer so we can
// send an explicit false (the field is nullable in the NICo REST schema).
// MaintenanceMessage is required (5-256 chars) when enabling and must be omitted
// when disabling.
type MachineMaintenanceUpdateRequest struct {
	SetMaintenanceMode *bool   `json:"setMaintenanceMode"`
	MaintenanceMessage *string `json:"maintenanceMessage,omitempty"`
}

type BmcResetArgs struct {
	MachineID string `json:"machine_id"`
	DataHall  string `json:"data_hall,omitempty"`
}

type BmcResetResult struct {
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
}

func (r *BmcResetResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machine_id": scriptrt.MakeStarValue("Target machine id", r.MachineID),
	}
}
