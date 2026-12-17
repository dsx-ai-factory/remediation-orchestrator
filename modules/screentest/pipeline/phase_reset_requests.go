// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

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

// PhaseResetRequest retains the original selection alongside the tick's outcome.
type PhaseResetRequest struct {
	EnqueuePhaseResetArgs
	Sequence        int64
	RequestedAt     time.Time
	Status          string
	ProcessedAt     *time.Time
	ProcessingRunID *int64
	Phases          []string
	RejectionReason *string
}

const RequestResetFromPhase = "reset_from_phase"

type PhaseResetPayload struct {
	Phase   PhaseType          `json:"phase"`
	Domains []PhaseResetDomain `json:"domains"`
}

type PhaseResetResult struct {
	Phases []string `json:"phases"`
}

func (args EnqueuePhaseResetArgs) requestArgs() (EnqueueRequestArgs, error) {
	payload, err := json.Marshal(PhaseResetPayload{Phase: args.Phase, Domains: args.Domains})
	if err != nil {
		return EnqueueRequestArgs{}, err
	}
	return EnqueueRequestArgs{RequestID: args.RequestID, Scope: args.Scope, Pipeline: args.Pipeline, RequestedBy: args.RequestedBy, Kind: RequestResetFromPhase, Payload: payload}, nil
}

func EnqueuePhaseReset(ctx context.Context, db txBeginner, args EnqueuePhaseResetArgs) (*PhaseResetRequest, error) {
	a, err := args.requestArgs()
	if err != nil {
		return nil, err
	}
	return phaseResetRequest(EnqueueRequest(ctx, db, a))
}

func GetPhaseResetRequest(ctx context.Context, db pgConn, id uuid.UUID) (*PhaseResetRequest, error) {
	return phaseResetRequest(GetRequest(ctx, db, id))
}

func phaseResetRequest(r *Request, err error) (*PhaseResetRequest, error) {
	if err != nil {
		return nil, err
	}
	var input PhaseResetPayload
	if err = json.Unmarshal(r.Payload, &input); err != nil {
		return nil, err
	}
	var result PhaseResetResult
	if r.Result != nil {
		if err = json.Unmarshal(r.Result, &result); err != nil {
			return nil, err
		}
	}
	return &PhaseResetRequest{EnqueuePhaseResetArgs: EnqueuePhaseResetArgs{RequestID: r.RequestID, Scope: r.Scope, Pipeline: r.Pipeline, RequestedBy: r.RequestedBy, Phase: input.Phase, Domains: input.Domains}, Sequence: r.Sequence, RequestedAt: r.RequestedAt, Status: r.Status, ProcessedAt: r.ProcessedAt, ProcessingRunID: r.ProcessingRunID, RejectionReason: r.FailureReason, Phases: result.Phases}, nil
}

// DecodePhaseReset checks the complete frozen selection before using any of it.
// A damaged payload must never silently narrow a reset to a subset of the nodes.
func DecodePhaseReset(raw json.RawMessage) (PhaseResetPayload, error) {
	var input PhaseResetPayload
	if err := json.Unmarshal(raw, &input); err != nil {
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
