// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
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
