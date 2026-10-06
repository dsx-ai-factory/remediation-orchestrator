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
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflownames"
)

func (s *store) replaceAgentSubgraphs(ctx context.Context, parent graphIdentity, subgraphs []agentSubgraphBuild) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		parentID, err := loadGraphRunID(ctx, tx, parent)
		if err != nil {
			return err
		}
		if err := deleteGraphLinksForParentTx(ctx, tx, parentID); err != nil {
			return err
		}
		for _, subgraph := range subgraphs {
			var childID int64
			var err error
			if subgraph.Store {
				childID, err = s.storeGraphTx(ctx, tx, subgraph.Identity, subgraph.Graph, subgraph.Source)
			} else {
				childID, err = loadGraphRunID(ctx, tx, subgraph.Identity)
			}
			if err != nil {
				return err
			}
			if err := upsertGraphLinkTx(ctx, tx, parentID, childID, subgraph.ParentSeq); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *store) loadAgentAttachmentsForGraph(ctx context.Context, workflowRunID int64, nodes []CausalGraphNode) ([]agentAttachment, error) {
	childEvents, err := s.loadAgentChildWorkflowEvents(ctx, workflowRunID)
	if err != nil {
		return nil, err
	}
	if len(childEvents) == 0 {
		return nil, nil
	}

	agentNodes := agentExecuteNodesBySeq(nodes)
	seenParent := map[int]bool{}
	attachments := make([]agentAttachment, 0)
	for _, child := range childEvents {
		parentSeq, ok := exactParentAgentSeq(agentNodes, child.StartSeq)
		if !ok || seenParent[parentSeq] || child.WorkflowID == "" || child.RunID == "" {
			continue
		}
		run, err := s.loadAgentRunByWorkflow(ctx, child.WorkflowID, child.RunID)
		if err != nil {
			return nil, err
		}
		if run.ID == 0 {
			continue
		}
		seenParent[parentSeq] = true
		attachments = append(attachments, agentAttachment{ParentSeq: parentSeq, Run: run})
	}
	sort.SliceStable(attachments, func(i, j int) bool {
		return attachments[i].ParentSeq < attachments[j].ParentSeq
	})
	return attachments, nil
}

func (s *store) loadAgentChildWorkflowEvents(ctx context.Context, workflowRunID int64) ([]childWorkflowEvent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.sequence_id, e.event_type, e.event_data
		FROM script_workflow_events e
		INNER JOIN script_workflow_runs r ON r.id = e.workflow_run_id
		WHERE e.workflow_run_id = @workflow_run_id
		  AND r.tenant_uuid = @tenant_uuid
		  AND e.event_type IN (@child_start, @child_complete, @child_fail)
		ORDER BY e.sequence_id
	`, pgx.NamedArgs{
		"workflow_run_id": workflowRunID,
		"tenant_uuid":     graphIdentityArgs(ctx, scriptGraphIdentity(workflowRunID))["tenant_uuid"],
		"child_start":     EventChildWorkflowStart,
		"child_complete":  EventChildWorkflowComplete,
		"child_fail":      EventChildWorkflowFail,
	})
	if err != nil {
		return nil, fmt.Errorf("query child workflow events for agent graph attachment: %w", err)
	}
	defer rows.Close()

	byStartSeq := map[int]childWorkflowEvent{}
	for rows.Next() {
		var seq int
		var eventType string
		var raw json.RawMessage
		if err := rows.Scan(&seq, &eventType, &raw); err != nil {
			return nil, fmt.Errorf("scan child workflow event: %w", err)
		}
		event := parseChildWorkflowEvent(seq, eventType, raw)
		if event.WorkflowType != workflownames.AgentWorkflow && event.WorkflowType != workflownames.DynamicAgentWorkflow {
			continue
		}
		if event.StartSeq == 0 {
			event.StartSeq = seq
		}
		current := byStartSeq[event.StartSeq]
		current.StartSeq = event.StartSeq
		current.WorkflowType = event.WorkflowType
		if event.WorkflowID != "" {
			current.WorkflowID = event.WorkflowID
		}
		if event.RunID != "" {
			current.RunID = event.RunID
		}
		byStartSeq[event.StartSeq] = current
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]childWorkflowEvent, 0, len(byStartSeq))
	for _, event := range byStartSeq {
		out = append(out, event)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].StartSeq < out[j].StartSeq
	})
	return out, nil
}

func parseChildWorkflowEvent(seq int, eventType string, raw json.RawMessage) childWorkflowEvent {
	var event childWorkflowEvent
	switch eventType {
	case EventChildWorkflowStart:
		var envelope struct {
			Details struct {
				WorkflowType string `json:"workflowType"`
				WorkflowID   string `json:"workflowId"`
				RunID        string `json:"runId"`
			} `json:"details"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			event.StartSeq = seq
			event.WorkflowType = envelope.Details.WorkflowType
			event.WorkflowID = envelope.Details.WorkflowID
			event.RunID = envelope.Details.RunID
		}
	case EventChildWorkflowComplete, EventChildWorkflowFail:
		var envelope struct {
			Details struct {
				WorkflowType                 string `json:"workflowType"`
				WorkflowID                   string `json:"workflowId"`
				RunID                        string `json:"runId"`
				ChildWorkflowStartSequenceID int    `json:"childWorkflowStartSequenceID"`
			} `json:"details"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			event.StartSeq = envelope.Details.ChildWorkflowStartSequenceID
			event.WorkflowType = envelope.Details.WorkflowType
			event.WorkflowID = envelope.Details.WorkflowID
			event.RunID = envelope.Details.RunID
		}
	}
	return event
}

func agentExecuteNodesBySeq(nodes []CausalGraphNode) []CausalGraphNode {
	out := make([]CausalGraphNode, 0)
	for _, node := range nodes {
		if isAgentExecuteFunction(node.Function) && node.ReturnSeqID != nil {
			out = append(out, node)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].SeqID < out[j].SeqID
	})
	return out
}

func exactParentAgentSeq(agentNodes []CausalGraphNode, childStartSeq int) (int, bool) {
	for _, node := range agentNodes {
		if node.ReturnSeqID == nil {
			continue
		}
		if childStartSeq >= node.SeqID && childStartSeq <= *node.ReturnSeqID {
			return node.SeqID, true
		}
	}
	return 0, false
}

func (s *store) loadAgentRunByWorkflow(ctx context.Context, workflowID, runID string) (agentRunRecord, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		SELECT id
		FROM agent_runs
		WHERE workflow_id = @workflow_id
		  AND run_id = @run_id
		  AND tenant_uuid = @tenant_uuid
	`, pgx.NamedArgs{
		"workflow_id": workflowID,
		"run_id":      runID,
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
	}).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return agentRunRecord{}, nil
		}
		return agentRunRecord{}, fmt.Errorf("query agent run for child workflow: %w", err)
	}
	return s.loadAgentRun(ctx, id)
}

func (s *store) loadAgentRun(ctx context.Context, agentRunID int64) (agentRunRecord, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, workflow_id, run_id, agent_label,
		       status, current_iteration, waiting_for_approval, last_error,
		       started_at, completed_at, elapsed_seconds,
		       final_choice, final_description, total_errors
		FROM agent_runs
		WHERE id = @agent_run_id
	`, pgx.NamedArgs{"agent_run_id": agentRunID})
	run, err := scanAgentRun(row)
	if err != nil {
		return agentRunRecord{}, err
	}
	messages, err := s.loadAgentMessages(ctx, run.ID)
	if err != nil {
		return agentRunRecord{}, err
	}
	toolCalls, err := s.loadAgentToolCalls(ctx, run.ID)
	if err != nil {
		return agentRunRecord{}, err
	}
	run.Messages = messages
	run.ToolCalls = toolCalls
	return run, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanAgentRun(row rowScanner) (agentRunRecord, error) {
	var run agentRunRecord
	var lastError sql.NullString
	var completedAt sql.NullTime
	var elapsedSeconds sql.NullInt64
	var finalChoice sql.NullString
	var finalDescription sql.NullString
	var totalErrors sql.NullInt64
	if err := row.Scan(
		&run.ID,
		&run.WorkflowID,
		&run.RunID,
		&run.Label,
		&run.Status,
		&run.CurrentIteration,
		&run.WaitingForApproval,
		&lastError,
		&run.StartedAt,
		&completedAt,
		&elapsedSeconds,
		&finalChoice,
		&finalDescription,
		&totalErrors,
	); err != nil {
		return agentRunRecord{}, fmt.Errorf("scan agent run for causal graph: %w", err)
	}
	if lastError.Valid {
		run.LastError = &lastError.String
	}
	if completedAt.Valid {
		run.CompletedAt = &completedAt.Time
	}
	if elapsedSeconds.Valid {
		run.ElapsedSeconds = &elapsedSeconds.Int64
	}
	if finalChoice.Valid {
		run.FinalChoice = &finalChoice.String
	}
	if finalDescription.Valid {
		run.FinalDescription = &finalDescription.String
	}
	if totalErrors.Valid {
		value := int(totalErrors.Int64)
		run.TotalErrors = &value
	}
	return run, nil
}

func (s *store) loadAgentMessages(ctx context.Context, agentRunID int64) ([]agentMessageRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sequence_id, iteration, role, content, created_at
		FROM agent_messages
		WHERE agent_run_id = @agent_run_id
		ORDER BY sequence_id ASC
	`, pgx.NamedArgs{"agent_run_id": agentRunID})
	if err != nil {
		return nil, fmt.Errorf("query agent messages for causal graph: %w", err)
	}
	defer rows.Close()

	var messages []agentMessageRecord
	for rows.Next() {
		var message agentMessageRecord
		if err := rows.Scan(&message.SequenceID, &message.Iteration, &message.Role, &message.Content, &message.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan agent message for causal graph: %w", err)
		}
		messages = append(messages, message)
	}
	return messages, rows.Err()
}

func (s *store) loadAgentToolCalls(ctx context.Context, agentRunID int64) ([]agentToolCallRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sequence_id, iteration, tool_name, tool_input, tool_output, error, duration_ms, created_at
		FROM agent_tool_calls
		WHERE agent_run_id = @agent_run_id
		ORDER BY sequence_id ASC
	`, pgx.NamedArgs{"agent_run_id": agentRunID})
	if err != nil {
		return nil, fmt.Errorf("query agent tool calls for causal graph: %w", err)
	}
	defer rows.Close()

	var toolCalls []agentToolCallRecord
	for rows.Next() {
		var toolCall agentToolCallRecord
		var toolInput, toolOutput, toolError sql.NullString
		var durationMs sql.NullInt64
		if err := rows.Scan(
			&toolCall.SequenceID,
			&toolCall.Iteration,
			&toolCall.ToolName,
			&toolInput,
			&toolOutput,
			&toolError,
			&durationMs,
			&toolCall.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan agent tool call for causal graph: %w", err)
		}
		if toolInput.Valid {
			toolCall.ToolInput = &toolInput.String
		}
		if toolOutput.Valid {
			toolCall.ToolOutput = &toolOutput.String
		}
		if toolError.Valid {
			toolCall.Error = &toolError.String
		}
		if durationMs.Valid {
			value := int(durationMs.Int64)
			toolCall.DurationMs = &value
		}
		toolCalls = append(toolCalls, toolCall)
	}
	return toolCalls, rows.Err()
}
