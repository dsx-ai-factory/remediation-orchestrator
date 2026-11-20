// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package akamai

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// CapacityHost preserves provider health and placement separately so a caller
// can verify ownership before using a health observation to request maintenance.
type CapacityHost struct {
	UUID           string        `json:"uuid"`
	Region         string        `json:"region"`
	HealthChangeDT string        `json:"health_change_dt"`
	GPUCount       int64         `json:"gpu_count"`
	IsHealthy      bool          `json:"is_healthy"`
	IsSpare        bool          `json:"is_spare"`
	InUse          bool          `json:"in_use"`
	SKU            string        `json:"sku"`
	LinodeID       *int64        `json:"linode_id"`
	VPC            []CapacityVPC `json:"vpc"`
}

func (v CapacityHost) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"uuid":             scriptrt.MakeStarValue("Host identifier matching instance.host_uuid.", v.UUID),
		"region":           scriptrt.MakeStarValue("Provider region.", v.Region),
		"health_change_dt": scriptrt.MakeStarValue("Provider timestamp, preserved verbatim; not an incident onset or freshness guarantee.", v.HealthChangeDT),
		"gpu_count":        scriptrt.MakeStarValue("GPU count reported for the host.", v.GPUCount),
		"is_healthy":       scriptrt.MakeStarValue("Provider health flag; does not establish workload readiness.", v.IsHealthy),
		"is_spare":         scriptrt.MakeStarValue("Provider spare-capacity classification.", v.IsSpare),
		"in_use":           scriptrt.MakeStarValue("Provider allocation flag; does not establish tenant ownership.", v.InUse),
		"sku":              scriptrt.MakeStarValue("Provider hardware SKU.", v.SKU),
		"linode_id":        scriptrt.MakeStarValue("Assigned Linode ID, or None when unassigned.", v.LinodeID),
		"vpc":              scriptrt.MakeStarValue("Reported VPC placements; empty when none are reported.", v.VPC),
	}
}

// CapacityVPC carries placement hints without treating a VPC as proof of ownership.
type CapacityVPC struct {
	VPCID    int64  `json:"vpc_id"`
	Label    string `json:"label"`
	SubnetID int64  `json:"subnet_id"`
	Type     string `json:"type"`
}

func (v CapacityVPC) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"vpc_id":    scriptrt.MakeStarValue("Provider VPC ID.", v.VPCID),
		"label":     scriptrt.MakeStarValue("Provider VPC label.", v.Label),
		"subnet_id": scriptrt.MakeStarValue("Provider subnet ID.", v.SubnetID),
		"type":      scriptrt.MakeStarValue("Provider network type.", v.Type),
	}
}

// CapacityHostPage keeps reads bounded to a provider page for Temporal history.
// Unlike Linode inventory, capacity pagination does not include a total count.
type CapacityHostPage struct {
	Items []CapacityHost `json:"items"`
	Page  int64          `json:"page"`
	Pages int64          `json:"pages"`
}

func (v CapacityHostPage) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"items": scriptrt.MakeStarValue("Validated host records; invalid rows fail the whole page.", v.Items),
		"page":  scriptrt.MakeStarValue("Current page number.", v.Page),
		"pages": scriptrt.MakeStarValue("Provider page count; separate reads are not an atomic snapshot.", v.Pages),
	}
}

func validateCapacityRequest(r request) error {
	if r.Region == "" || strings.Trim(r.Region, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return invalid("region must be a nonempty lowercase provider region slug")
	}
	if r.Page < 1 {
		return invalid("page must be positive")
	}
	return nil
}

func decodeCapacityPage(r request, b []byte) (*CapacityHostPage, error) {
	var wire struct {
		Data  []json.RawMessage `json:"data"`
		Page  *int64            `json:"page"`
		Pages *int64            `json:"pages"`
	}
	if json.Unmarshal(b, &wire) != nil || wire.Data == nil || wire.Page == nil || wire.Pages == nil {
		return nil, contract("capacity data, page and pages must be present and non-null")
	}
	if *wire.Page != r.Page || *wire.Pages < 0 ||
		(*wire.Pages < *wire.Page && (*wire.Pages != 0 || *wire.Page != 1 || len(wire.Data) != 0)) ||
		(len(wire.Data) == 0 && *wire.Pages > 1) {
		return nil, contract("inconsistent capacity pagination metadata")
	}
	p := &CapacityHostPage{Items: []CapacityHost{}, Page: *wire.Page, Pages: *wire.Pages}
	seen := make(map[string]bool)
	for _, raw := range wire.Data {
		host, err := decodeCapacityHost(raw)
		if err != nil {
			return nil, err
		}
		if host.Region != r.Region {
			return nil, contract("capacity host does not match requested region")
		}
		if seen[host.UUID] {
			return nil, contract("duplicate capacity host UUID")
		}
		seen[host.UUID] = true
		p.Items = append(p.Items, *host)
	}
	return p, nil
}

func decodeCapacityHost(raw []byte) (*CapacityHost, error) {
	// Pointers distinguish absent health flags from false, which can trigger repair.
	var wire struct {
		*CapacityHost
		IsHealthy *bool           `json:"is_healthy"`
		IsSpare   *bool           `json:"is_spare"`
		InUse     *bool           `json:"in_use"`
		LinodeID  json.RawMessage `json:"linode_id"`
	}
	wire.CapacityHost = &CapacityHost{}
	if json.Unmarshal(raw, &wire) != nil || wire.CapacityHost == nil || wire.IsHealthy == nil || wire.IsSpare == nil || wire.InUse == nil {
		return nil, contract("capacity host requires boolean is_healthy, is_spare and in_use fields")
	}
	v := wire.CapacityHost
	if strings.TrimSpace(v.UUID) == "" || v.Region == "" || v.GPUCount < 0 {
		return nil, contract("invalid capacity host identity or GPU count")
	}
	if len(wire.LinodeID) == 0 || json.Unmarshal(wire.LinodeID, &v.LinodeID) != nil || (v.LinodeID != nil && *v.LinodeID <= 0) {
		return nil, contract("capacity linode_id must be a positive integer or null")
	}
	v.IsHealthy, v.IsSpare, v.InUse = *wire.IsHealthy, *wire.IsSpare, *wire.InUse
	if v.InUse && v.LinodeID == nil {
		return nil, contract("in-use capacity host has no Linode ID")
	}
	if v.VPC == nil {
		v.VPC = []CapacityVPC{}
	}
	return v, nil
}

func capacityRequestPath(r request) (string, error) {
	query := url.Values{}
	for _, key := range workflow.DeterministicKeys(r.Params) {
		if strings.TrimSpace(key) == "" {
			return "", invalid("capacity query parameter names must not be blank")
		}
		if r.Action == "list_capacity_hosts" && (strings.EqualFold(key, "region") || strings.EqualFold(key, "page")) {
			return "", invalid("params must not override region or page")
		}
		query.Set(key, r.Params[key])
	}
	path := "/capacity"
	if r.Action == "list_capacity_hosts" {
		if err := validateCapacityRequest(r); err != nil {
			return "", err
		}
		query.Set("region", r.Region)
		query.Set("page", strconv.FormatInt(r.Page, 10))
	} else {
		if !validNodeID(r.HostUUID) || strings.TrimSpace(r.HostUUID) != r.HostUUID {
			return "", invalid("uuid must be a nonempty host identifier without separators or controls")
		}
		path += "/" + url.PathEscape(r.HostUUID)
	}
	if len(query) != 0 {
		path += "?" + query.Encode()
	}
	return path, nil
}

func decodeCapacityHostResponse(r request, b []byte) (*CapacityHost, error) {
	// UUID lookup returns a host object directly; list pagination is a separate contract.
	host, err := decodeCapacityHost(b)
	if err != nil {
		return nil, err
	}
	if host.UUID != r.HostUUID {
		return nil, contract("capacity UUID does not match requested host")
	}
	return host, nil
}
