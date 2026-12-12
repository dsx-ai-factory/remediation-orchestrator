// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package akamai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

type Instance struct {
	ID           int64    `json:"id"`
	Label        string   `json:"label"`
	Region       string   `json:"region"`
	Status       string   `json:"status"`
	HostUUID     string   `json:"host_uuid"`
	IPv4         []string `json:"ipv4"`
	IPv6         *string  `json:"ipv6"`
	Tags         []string `json:"tags"`
	Type         string   `json:"type"`
	LKEClusterID *int64   `json:"lke_cluster_id"`
}

func (v Instance) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":             scriptrt.MakeStarValue("Provider id.", v.ID),
		"label":          scriptrt.MakeStarValue("Provider label.", v.Label),
		"region":         scriptrt.MakeStarValue("Provider region.", v.Region),
		"status":         scriptrt.MakeStarValue("Provider status.", v.Status),
		"host_uuid":      scriptrt.MakeStarValue("Provider placement identifier; not a health certificate.", v.HostUUID),
		"ipv4":           scriptrt.MakeStarValue("Provider-reported IPv4 addresses.", v.IPv4),
		"ipv6":           scriptrt.MakeStarValue("Provider-reported IPv6 CIDR, when assigned.", v.IPv6),
		"tags":           scriptrt.MakeStarValue("Provider tags for inventory selection.", v.Tags),
		"type":           scriptrt.MakeStarValue("Provider instance plan.", v.Type),
		"lke_cluster_id": scriptrt.MakeStarValue("Provider lke_cluster_id.", v.LKEClusterID),
	}
}

type LKEWorkerRef struct {
	InstanceID int64  `json:"instance_id"`
	ClusterID  int64  `json:"cluster_id"`
	PoolID     int64  `json:"pool_id"`
	NodeID     string `json:"node_id"`
	Region     string `json:"region"`
}

func (v LKEWorkerRef) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"instance_id": scriptrt.MakeStarValue("Provider instance_id.", v.InstanceID),
		"cluster_id":  scriptrt.MakeStarValue("Provider cluster_id.", v.ClusterID),
		"pool_id":     scriptrt.MakeStarValue("Provider pool_id.", v.PoolID),
		"node_id":     scriptrt.MakeStarValue("Provider node_id.", v.NodeID),
		"region":      scriptrt.MakeStarValue("Provider region.", v.Region),
	}
}

type Entity struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Label string `json:"label"`
	URL   string `json:"url"`
}

func (v Entity) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":    scriptrt.MakeStarValue("Provider id.", v.ID),
		"type":  scriptrt.MakeStarValue("Provider type.", v.Type),
		"label": scriptrt.MakeStarValue("Provider label.", v.Label),
		"url":   scriptrt.MakeStarValue("Provider url.", v.URL),
	}
}

type Ticket struct {
	Description string   `json:"description"`
	ID          int64    `json:"id"`
	Summary     string   `json:"summary"`
	Status      string   `json:"status"`
	Updated     string   `json:"updated"`
	Opened      string   `json:"opened"`
	Closed      *string  `json:"closed"`
	Closable    bool     `json:"closable"`
	Entity      *Entity  `json:"entity"`
	Severity    *string  `json:"severity"`
	Attachments []string `json:"attachments"`
}

var errInvalidTicketSeverity = errors.New("invalid ticket severity")

func (v *Ticket) UnmarshalJSON(b []byte) error {
	type ticket Ticket
	var wire struct {
		*ticket
		Severity json.RawMessage `json:"severity"`
	}
	wire.ticket = (*ticket)(v)
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	v.Severity = nil
	if len(wire.Severity) == 0 || bytes.Equal(wire.Severity, []byte("null")) {
		return nil
	}
	var severity string
	if err := json.Unmarshal(wire.Severity, &severity); err != nil {
		var number int
		if err := json.Unmarshal(wire.Severity, &number); err != nil || number < 1 || number > 4 {
			return errInvalidTicketSeverity
		}
		severity = strconv.Itoa(number)
	}
	switch severity {
	case "low", "moderate", "major", "1", "2", "3", "4":
		v.Severity = &severity
		return nil
	default:
		return errInvalidTicketSeverity
	}
}

func (v Ticket) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"description": scriptrt.MakeStarValue("Ticket description.", v.Description),
		"id":          scriptrt.MakeStarValue("Provider id.", v.ID),
		"summary":     scriptrt.MakeStarValue("Provider summary.", v.Summary),
		"status":      scriptrt.MakeStarValue("Provider status.", v.Status),
		"updated":     scriptrt.MakeStarValue("Provider updated.", v.Updated),
		"opened":      scriptrt.MakeStarValue("Provider opened.", v.Opened),
		"closed":      scriptrt.MakeStarValue("Provider closed.", v.Closed),
		"closable":    scriptrt.MakeStarValue("Provider closable.", v.Closable),
		"entity":      scriptrt.MakeStarValue("Provider entity.", v.Entity),
		"severity":    scriptrt.MakeStarValue("Provider severity.", v.Severity),
		"attachments": scriptrt.MakeStarValue("Provider attachments.", v.Attachments),
	}
}

type SubmissionReceipt struct {
	Action     string  `json:"action"`
	InstanceID *int64  `json:"instance_id"`
	ClusterID  *int64  `json:"cluster_id"`
	NodeID     *string `json:"node_id"`
	TicketID   *int64  `json:"ticket_id"`
	ObservedAt string  `json:"observed_at"`
}

func (v SubmissionReceipt) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"action":      scriptrt.MakeStarValue("Provider action.", v.Action),
		"instance_id": scriptrt.MakeStarValue("Provider instance_id.", v.InstanceID),
		"cluster_id":  scriptrt.MakeStarValue("Provider cluster_id.", v.ClusterID),
		"node_id":     scriptrt.MakeStarValue("Provider node_id.", v.NodeID),
		"ticket_id":   scriptrt.MakeStarValue("Provider ticket_id.", v.TicketID),
		"observed_at": scriptrt.MakeStarValue("Time the worker observed the acknowledgement.", v.ObservedAt),
	}
}

// LKENode is a managed worker; InstanceID is nil when unreported or allocation is pending.
type LKENode struct {
	ID         string `json:"id"`
	InstanceID *int64 `json:"instance_id"`
	PoolID     *int64 `json:"pool_id"`
	Status     string `json:"status"`
}

func (v LKENode) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":          scriptrt.MakeStarValue("Opaque LKE worker ID, distinct from a Kubernetes node name.", v.ID),
		"instance_id": scriptrt.MakeStarValue("Linode instance ID, or None when unavailable; never a proven repair target.", v.InstanceID),
		"pool_id":     scriptrt.MakeStarValue("Pool ID when returned by the provider.", v.PoolID),
		"status":      scriptrt.MakeStarValue("Provider worker state.", v.Status),
	}
}

// LKENodePool contains the workers needed for inventory joins and replacement observation.
type LKENodePool struct {
	ID    int64     `json:"id"`
	Nodes []LKENode `json:"nodes"`
}

func (v LKENodePool) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":    scriptrt.MakeStarValue("Provider pool ID.", v.ID),
		"nodes": scriptrt.MakeStarValue("Current workers, including pending allocations.", v.Nodes),
	}
}

// Pages stay bounded at the activity boundary; scripts decide how much inventory to collect.
type page[T any] struct {
	Items   []T         `json:"data"`
	Page    int64       `json:"page"`
	Pages   int64       `json:"pages"`
	Results int64       `json:"results"`
	Issues  []PageIssue `json:"issues,omitempty"`
}

func (v page[T]) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"items":    scriptrt.MakeStarValue("Items on this page.", v.Items),
		"page":     scriptrt.MakeStarValue("Current page.", v.Page),
		"pages":    scriptrt.MakeStarValue("Total pages observed by the provider.", v.Pages),
		"results":  scriptrt.MakeStarValue("Provider result count, including rejected rows.", v.Results),
		"issues":   scriptrt.MakeStarValue("Rejected rows and their zero-based source indexes.", v.Issues),
		"complete": scriptrt.MakeStarValue("Whether every row on this page decoded successfully.", len(v.Issues) == 0),
	}
}

// LKENodePoolPage is one page of managed worker pools.
type LKENodePoolPage page[LKENodePool]

func (v LKENodePoolPage) Attrs() scriptrt.StarDict { return page[LKENodePool](v).Attrs() }

// PageIssue identifies a rejected inventory row without copying provider content into errors.
type PageIssue struct {
	Index  int64  `json:"index"`
	Reason string `json:"reason"`
}

func (v PageIssue) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"index":  scriptrt.MakeStarValue("Zero-based row index in the provider page.", v.Index),
		"reason": scriptrt.MakeStarValue("Local validation failure; excludes provider content.", v.Reason),
	}
}

// InstancePage is one page of provider inventory for stack-owned registry collectors.
type InstancePage page[Instance]

func (v InstancePage) Attrs() scriptrt.StarDict { return page[Instance](v).Attrs() }

// TicketPage is one page of support tickets, open tickets first.
type TicketPage page[Ticket]

func (v TicketPage) Attrs() scriptrt.StarDict { return page[Ticket](v).Attrs() }

func validateInstance(v *Instance) error {
	if v.ID <= 0 {
		return contract("id must be positive")
	}
	if v.LKEClusterID != nil && *v.LKEClusterID <= 0 {
		return contract("lke_cluster_id must be positive when present")
	}
	return nil
}

func validateNode(v *LKENode) error {
	if !validNodeID(v.ID) {
		return contract("id must be an opaque worker ID")
	}
	if v.InstanceID != nil && *v.InstanceID <= 0 {
		return contract("instance_id must be positive when present")
	}
	if v.PoolID != nil && *v.PoolID <= 0 {
		return contract("pool_id must be positive when present")
	}
	return nil
}

func validatePool(v *LKENodePool) error {
	if v.ID <= 0 {
		return contract("id must be positive")
	}
	if v.Nodes == nil {
		return contract("nodes must be present and non-null")
	}
	for i := range v.Nodes {
		if err := validateNode(&v.Nodes[i]); err != nil {
			return contract(fmt.Sprintf("nodes[%d]", i), err.Error())
		}
		if v.Nodes[i].PoolID != nil && *v.Nodes[i].PoolID != v.ID {
			return contract(fmt.Sprintf("nodes[%d].pool_id does not match pool id", i))
		}
	}
	return nil
}

func validateTicket(v *Ticket) error {
	if v.ID <= 0 {
		return contract("id must be positive")
	}
	if v.Entity != nil && (v.Entity.ID < 0 || v.Entity.Type == "" ||
		(v.Entity.Type == "linode" || v.Entity.Type == "lkecluster") && v.Entity.ID <= 0) {
		return contract("entity.id or entity.type is invalid")
	}
	return nil
}
