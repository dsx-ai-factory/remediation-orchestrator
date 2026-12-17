// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// PhaseResetTarget pins the hardware even if the hostname moves.
type PhaseResetTarget struct {
	Hostname         string `json:"hostname"`
	DatacenterNodeID string `json:"datacenter_node_id"`
}

// PhaseResetDomain preserves the selection and membership total at submission.
type PhaseResetDomain struct {
	Name    string             `json:"name"`
	Total   int                `json:"total"`
	Targets []PhaseResetTarget `json:"targets"`
}

// EnqueuePhaseResetArgs is frozen across retries of the submitting activity.
type EnqueuePhaseResetArgs struct {
	RequestID   uuid.UUID
	Scope       PipelineScope
	Pipeline    string
	Phase       PhaseType
	Domains     []PhaseResetDomain
	RequestedBy string
}

// RequestResetFromPhase identifies resets starting at a named phase.
const RequestResetFromPhase = "reset_from_phase"

// PhaseResetPayload stores the selection as it was at submission.
type PhaseResetPayload struct {
	Phase   PhaseType          `json:"phase"`
	Domains []PhaseResetDomain `json:"domains"`
}

// PhaseResetResult lists affected phases in pass order.
type PhaseResetResult struct {
	Phases []string `json:"phases"`
}

// RequestArgs freezes the typed selection for the shared enqueue activity.
func (args EnqueuePhaseResetArgs) RequestArgs() (EnqueueRequestArgs, error) {
	payload, err := json.Marshal(PhaseResetPayload{Phase: args.Phase, Domains: args.Domains})
	if err != nil {
		return EnqueueRequestArgs{}, err
	}
	return EnqueueRequestArgs{RequestID: args.RequestID, Scope: args.Scope, Pipeline: args.Pipeline, RequestedBy: args.RequestedBy, Kind: RequestResetFromPhase, Payload: payload}, nil
}

// DecodePhaseReset checks the complete frozen selection before using any of it.
// A damaged payload must never silently narrow a reset to a subset of the nodes.
func DecodePhaseReset(raw json.RawMessage) (PhaseResetPayload, error) {
	var input PhaseResetPayload
	// A differently cased field must never overwrite the canonical targets.
	if err := jsonv2.Unmarshal(raw, &input, jsonv2.RejectUnknownMembers(true)); err != nil {
		return PhaseResetPayload{}, errors.New("invalid reset_from_phase payload")
	}
	if !input.Phase.Valid() || input.Phase == PhaseNone {
		return PhaseResetPayload{}, errors.New("invalid reset phase")
	}
	if len(input.Domains) == 0 {
		return PhaseResetPayload{}, errors.New("reset requires at least one domain")
	}
	domains := make(map[string]bool)
	hosts := make(map[string]bool)
	ids := make(map[string]bool)
	for _, d := range input.Domains {
		if strings.TrimSpace(d.Name) == "" || domains[d.Name] || len(d.Targets) == 0 || d.Total < len(d.Targets) {
			return PhaseResetPayload{}, errors.New("invalid reset domain or target count")
		}
		domains[d.Name] = true
		for _, t := range d.Targets {
			if strings.TrimSpace(t.Hostname) == "" || strings.TrimSpace(t.DatacenterNodeID) == "" || hosts[t.Hostname] || ids[t.DatacenterNodeID] {
				return PhaseResetPayload{}, errors.New("missing or duplicate reset hostname or node ID")
			}
			hosts[t.Hostname] = true
			ids[t.DatacenterNodeID] = true
		}
	}
	return input, nil
}

func applyPhaseReset(ctx context.Context, tx pgx.Tx, r *Request, spec []SpecPhase) (requestOutcome, error) {
	input, err := DecodePhaseReset(r.Payload)
	if err != nil {
		return failedRequest(err.Error()), nil
	}
	phases, err := resetNodesFromPhase(ctx, tx, input.resetArgs(r), r.Scope, spec)
	if errors.Is(err, ErrResetValidation) {
		// All reset validation precedes the first write, so committing the failure cannot commit partial effects.
		return failedRequest(err.Error()), nil
	}
	if err != nil {
		return requestOutcome{}, err
	}
	result, err := json.Marshal(PhaseResetResult{Phases: phases})
	if err != nil {
		return requestOutcome{}, err
	}
	return requestOutcome{result: result}, nil
}

func (input PhaseResetPayload) resetArgs(r *Request) ResetNodesFromPhaseArgs {
	args := ResetNodesFromPhaseArgs{
		Phase: input.Phase, ResetAt: r.RequestedAt, CreatedBy: r.RequestedBy,
		DatacenterNodeHostnames: make(map[string]string), DomainByHostname: make(map[string]string),
	}
	for _, domain := range input.Domains {
		for _, target := range domain.Targets {
			args.DatacenterNodeIDs = append(args.DatacenterNodeIDs, target.DatacenterNodeID)
			args.DatacenterNodeHostnames[target.DatacenterNodeID] = target.Hostname
			args.DomainByHostname[target.Hostname] = domain.Name
		}
	}
	return args
}
