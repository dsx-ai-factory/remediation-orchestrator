// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package launchlayer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type operationArgs struct {
	Operation   string `json:"operation"`
	ID          string `json:"id,omitempty"`
	PeerVPCID   string `json:"peer_vpc_id,omitempty"`
	PayloadJSON string `json:"payload_json,omitempty"`
}

// Response exposes resource data as JSON for scripts to inspect.
// ID and Status allow readiness polling without parsing that document in a workflow.
type Response struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	BodyJSON  string `json:"body_json"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

func response(value any, id, status string) (*Response, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, errors.New("encode LaunchLayer activity result")
	}
	return &Response{ID: id, Status: status, BodyJSON: string(encoded)}, nil
}

func (c *apiClient) execute(ctx context.Context, args operationArgs) (*Response, error) {
	result, err := c.executeOperation(ctx, args)
	if err != nil {
		return nil, classifyError(err)
	}
	return result, nil
}

func (c *apiClient) executeOperation(ctx context.Context, args operationArgs) (*Response, error) {
	switch args.Operation {
	case "ensure_vpc", "ensure_tenant_operations_vpc", "get_vpc":
		var value *vpc
		var err error
		switch args.Operation {
		case "ensure_tenant_operations_vpc":
			name, nameErr := tenantOperationsVPCName(args.ID)
			if nameErr != nil {
				return nil, nameErr
			}
			value, err = c.ensureVPC(ctx, name)
		case "ensure_vpc":
			value, err = c.ensureVPC(ctx, args.ID)
		default:
			value, err = c.getVPC(ctx, args.ID)
		}
		if err != nil {
			return nil, err
		}
		result, err := response(value, value.ID, value.Status)
		if err == nil {
			result.UpdatedAt = value.UpdatedAt
		}
		return result, err
	case "ensure_vpc_peering", "get_vpc_peering":
		return c.vpcPeering(ctx, args)
	case "create_instance":
		return c.createInstance(ctx, args.PayloadJSON)
	case "get_instance", "get_request":
		return c.getComputeResource(ctx, args.Operation, args.ID)
	case "list_instances", "list_requests":
		query := url.Values{"org_id": {c.cfg.OrgID}}
		if args.ID != "" {
			if !resourceID.MatchString(args.ID) {
				return nil, invalid("invalid VPC ID")
			}
			query.Set("vpc_id", args.ID)
		}
		path := "/v1/instances"
		if args.Operation == "list_requests" {
			path = "/v1/requests"
		}
		var value json.RawMessage
		if err := c.request(ctx, c.cfg.ComputeURL, http.MethodGet, path, query, nil, &value); err != nil {
			return nil, err
		}
		return response(value, "", "")
	default:
		return nil, invalid("unsupported LaunchLayer operation")
	}
}

func (c *apiClient) vpcPeering(ctx context.Context, args operationArgs) (*Response, error) {
	if args.ID == args.PeerVPCID {
		return nil, invalid("peering requires two different VPCs")
	}
	first, err := c.getVPC(ctx, args.ID)
	if err != nil {
		return nil, err
	}
	second, err := c.getVPC(ctx, args.PeerVPCID)
	if err != nil {
		return nil, err
	}
	for _, peer := range first.PeeredWith {
		if peer.VPCID == second.ID && peer.Status != "DELETED" {
			return response(peer, peer.ID, peer.Status)
		}
	}
	if args.Operation == "get_vpc_peering" {
		return nil, &apiError{status: http.StatusNotFound}
	}
	if first.Status != "READY" || second.Status != "READY" {
		return nil, invalid("both VPCs must be READY before peering")
	}
	input := struct {
		VPC1ID string `json:"vpc1_id"`
		VPC2ID string `json:"vpc2_id"`
	}{first.ID, second.ID}
	var value struct {
		ID     string `json:"peering_id"`
		VPC1ID string `json:"vpc1_id"`
		VPC2ID string `json:"vpc2_id"`
		Status string `json:"status"`
	}
	if err := c.request(ctx, c.cfg.VPCURL, http.MethodPost, "/v1/vpc-peerings", nil, input, &value); err != nil {
		var apiErr *apiError
		if errors.As(err, &apiErr) && apiErr.status == http.StatusConflict {
			// Another creator may have won after our initial read; never repeat the POST here.
			current, lookupErr := c.getVPC(ctx, first.ID)
			if lookupErr != nil {
				return nil, lookupErr
			}
			for _, peer := range current.PeeredWith {
				if peer.VPCID == second.ID && peer.ID != "" && (peer.Status == "PENDING" || peer.Status == "READY") {
					return response(peer, peer.ID, peer.Status)
				}
			}
		}
		return nil, err
	}
	if value.ID == "" || ((value.VPC1ID != first.ID || value.VPC2ID != second.ID) && (value.VPC1ID != second.ID || value.VPC2ID != first.ID)) {
		return nil, invalid("peering response does not match requested VPC pair")
	}
	return response(value, value.ID, value.Status)
}

type provisioning struct {
	ProfileRef            string          `json:"profile_ref,omitempty"`
	ClusterNodeProfileRef string          `json:"cluster_node_profile_ref,omitempty"`
	ProfileArgs           json.RawMessage `json:"profile_args,omitempty"`
}

type securityGroups struct {
	Primary []string `json:"primary_network_interface"`
	GPU     []string `json:"gpu_network_interface"`
}

// instanceInput deliberately omits owner and count: one module has one configured
// tenant identity, and create_instance submits exactly one instance.
type instanceInput struct {
	InstanceType         string          `json:"instance_type"`
	VPCID                string          `json:"vpc_id"`
	BlockDeviceMapping   []string        `json:"block_device_mapping,omitempty"`
	SSHPublicKey         string          `json:"ssh_public_key,omitempty"`
	SSHTrustedUserCAKeys string          `json:"ssh_trusted_user_ca_keys,omitempty"`
	FulfillmentStrategy  string          `json:"fulfillment_strategy"`
	Provisioning         *provisioning   `json:"provisioning,omitempty"`
	SecurityGroups       *securityGroups `json:"security_groups"`
}

func (c *apiClient) createInstance(ctx context.Context, payload string) (*Response, error) {
	if len(payload) > maxResponseBytes {
		return nil, invalid("instance request exceeds 1 MiB")
	}
	var input instanceInput
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return nil, invalid("invalid instance JSON or unsupported request field")
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF {
		return nil, invalid("instance request must contain exactly one JSON object")
	}
	if input.InstanceType == "" || input.SecurityGroups == nil || c.cfg.UserID == "" || c.cfg.Username == "" {
		return nil, invalid("instance_type, security_groups, and configured user_id and username are required")
	}
	switch input.FulfillmentStrategy {
	case "BEST_EFFORT", "ALL_OR_NOTHING", "WAIT_FOR_RESOURCE":
	default:
		return nil, invalid("invalid fulfillment_strategy")
	}
	vpc, err := c.getVPC(ctx, input.VPCID)
	if err != nil {
		return nil, err
	}
	if vpc.Status != "READY" {
		return nil, invalid("instance VPC must be READY")
	}
	request := struct {
		instanceInput
		Owner        owner `json:"owner"`
		NumInstances int   `json:"num_instances"`
	}{input, owner{OrgID: c.cfg.OrgID, UserID: c.cfg.UserID, Username: c.cfg.Username}, 1}
	var value struct {
		RequestID string `json:"request_id"`
		Status    string `json:"status"`
	}
	if err := c.request(ctx, c.cfg.ComputeURL, http.MethodPost, "/v1/requests", nil, request, &value); err != nil {
		return nil, err
	}
	if value.RequestID == "" {
		return nil, errors.New("compute submission returned no request ID; outcome is unknown")
	}
	return response(value, value.RequestID, value.Status)
}

func (c *apiClient) getComputeResource(ctx context.Context, operation, id string) (*Response, error) {
	if !resourceID.MatchString(id) {
		return nil, invalid("invalid compute resource ID")
	}
	path := "/v1/instances/"
	if operation == "get_request" {
		path = "/v1/requests/"
	}
	var raw json.RawMessage
	if err := c.request(ctx, c.cfg.ComputeURL, http.MethodGet, path+id, nil, nil, &raw); err != nil {
		return nil, err
	}
	var identity struct {
		InstanceID string `json:"instance_id"`
		RequestID  string `json:"request_id"`
		OrgID      string `json:"org_id"`
		Owner      owner  `json:"owner"`
		Status     string `json:"status"`
	}
	if err := json.Unmarshal(raw, &identity); err != nil {
		return nil, errors.New("decode compute identity")
	}
	if operation == "get_request" {
		if identity.RequestID != id || identity.OrgID != c.cfg.OrgID {
			return nil, invalid("request identity or organization mismatch")
		}
	} else if identity.InstanceID != id || identity.Owner.OrgID != c.cfg.OrgID {
		return nil, invalid("instance identity or organization mismatch")
	}
	return response(raw, id, identity.Status)
}
