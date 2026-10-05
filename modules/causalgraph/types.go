// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"encoding/json"
	"time"
)

const (
	RoleTrigger        = "TRIGGER"
	RoleDiagnosis      = "DIAGNOSIS"
	RolePrecheck       = "PRECHECK"
	RoleAction         = "ACTION"
	RoleCollection     = "COLLECTION"
	RoleParsing        = "PARSING"
	RoleDecision       = "DECISION"
	RoleFix            = "FIX"
	RoleValidation     = "VALIDATION"
	RoleEscalation     = "ESCALATION"
	RolePostEscalation = "POST_ESCALATION"
	RoleTerminal       = "TERMINAL"
	RoleNoise          = "NOISE"
)

const (
	EdgeCaused      = "CAUSED"
	EdgeAttempted   = "ATTEMPTED"
	EdgeValidatedBy = "VALIDATED_BY"
	EdgeFailedThen  = "FAILED_THEN"
	EdgeEscalatedTo = "ESCALATED_TO"
	EdgeResolvedVia = "RESOLVED_VIA"
	EdgeThen        = "THEN"
)

const (
	InferredOutcomeSuccess     = "SUCCESS"
	InferredOutcomeFail        = "FAIL"
	InferredOutcomeNotInferred = "NOT_INFERRED"
)

const (
	EventFunctionCall          = "FunctionCall"
	EventFunctionReturn        = "FunctionReturn"
	EventFunctionError         = "FunctionError"
	EventFunctionRunning       = "RUNNING"
	EventChildWorkflowStart    = "ChildWorkflowStart"
	EventChildWorkflowComplete = "ChildWorkflowComplete"
	EventChildWorkflowFail     = "ChildWorkflowFail"
)

const defaultCallPathDepth = 3

type graphType string

const (
	graphTypeScript graphType = "script"
	graphTypeAgent  graphType = "agent"
)

type graphIdentity struct {
	rootWorkflowRunID int64
	graphType         graphType
	graphRunID        int64
}

type CausalGraphNode struct {
	SeqID           int    `json:"seq"`
	ReturnSeqID     *int   `json:"return_seq,omitempty"`
	Function        string `json:"function"`
	Role            string `json:"role"`
	InferredOutcome string `json:"inferred_outcome"`
	Summary         string `json:"summary,omitempty"`
	SubgraphRef     string `json:"subgraph_ref,omitempty"`
	ArgsDetail      string `json:"args_detail,omitempty"`
	ReturnDetail    string `json:"return_detail,omitempty"`
	ClassifiedBy    string `json:"-"`
	Subcommand      string `json:"-"`
	CallPath        string `json:"-"`
}

type CausalEdge struct {
	FromSeq  int    `json:"from"`
	ToSeq    int    `json:"to"`
	EdgeType string `json:"type"`
}

type CausalGraph struct {
	Nodes     []CausalGraphNode         `json:"nodes"`
	Edges     []CausalEdge              `json:"edges"`
	Subgraphs map[string]CausalSubgraph `json:"subgraphs,omitempty"`
}

type CausalSubgraph struct {
	Kind      string            `json:"kind"`
	ParentSeq int               `json:"parent_seq"`
	AgentRun  AgentRunReference `json:"agent_run"`
	Nodes     []CausalGraphNode `json:"nodes"`
	Edges     []CausalEdge      `json:"edges"`
}

type AgentRunReference struct {
	ID                 int64      `json:"id"`
	WorkflowID         string     `json:"workflow_id"`
	RunID              string     `json:"run_id"`
	Label              string     `json:"label"`
	Status             string     `json:"status"`
	CurrentIteration   int        `json:"current_iteration"`
	WaitingForApproval bool       `json:"waiting_for_approval"`
	LastError          *string    `json:"last_error,omitempty"`
	StartedAt          time.Time  `json:"started_at"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
	ElapsedSeconds     *int64     `json:"elapsed_seconds,omitempty"`
	FinalChoice        *string    `json:"final_choice,omitempty"`
	FinalDescription   *string    `json:"final_description,omitempty"`
	TotalErrors        *int       `json:"total_errors,omitempty"`
}

type CausalGraphMetadata struct {
	WorkflowRunID       int64           `json:"workflow_run_id"`
	WorkflowID          string          `json:"workflow_id"`
	RunID               string          `json:"run_id"`
	PreviousRunID       string          `json:"previous_run_id,omitempty"`
	ScriptID            string          `json:"script_id,omitempty"`
	ScriptName          string          `json:"script_name"`
	WorkflowName        string          `json:"workflow_name,omitempty"`
	ExecutionMetadata   json.RawMessage `json:"execution_metadata,omitempty"`
	StartedAt           time.Time       `json:"started_at"`
	CompletedAt         *time.Time      `json:"completed_at,omitempty"`
	WorkflowStatus      string          `json:"workflow_status"`
	WorkflowComplete    bool            `json:"workflow_complete"`
	SourceMaxSequenceID int             `json:"source_max_sequence_id"`
	Rebuilt             bool            `json:"rebuilt"`
}

type CausalGraphResult struct {
	Metadata CausalGraphMetadata `json:"metadata"`
	Graph    CausalGraph         `json:"graph"`
}

type WorkflowEvent struct {
	SequenceID       int             `db:"sequence_id"`
	EventType        string          `db:"event_type"`
	FunctionName     *string         `db:"function_name"`
	ParentSequenceID *int            `db:"parent_sequence_id"`
	EventData        json.RawMessage `db:"event_data"`
	EventTimestamp   *time.Time      `db:"event_timestamp"`
}

type CallTreeNode struct {
	FunctionName    string
	CallSeqID       int
	ReturnSeqID     *int
	ReturnType      string
	CallEventData   json.RawMessage
	ReturnEventData json.RawMessage
	Parent          *CallTreeNode
	Children        []*CallTreeNode
}
