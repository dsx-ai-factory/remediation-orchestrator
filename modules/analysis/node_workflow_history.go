// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package analysis

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

const nodeWorkflowHistorySystemPrompt = `You summarize recent Maestro causal workflow signals for a recidivism diagnostic agent.

Return strict JSON only. Do not wrap it in Markdown.

## Input

The user prompt contains recent workflows for one node. Each workflow has node-history context plus a causal_workflow_signal summary.

## Goal

Create a short brief that helps the next recidivism agent understand what keeps happening to this node before it runs current diagnostics. Focus on repeated themes, not a play-by-play.

## Rules

- Use only the supplied workflow signals and node-history fields.
- Treat the first workflow marked is_current=true as the current workflow.
- Keep every string short and ticket-ready.
- Call out when failures appear related even if signatures differ.
- recommended_current_checks should be concrete diagnostic angles for the next agent, not destructive remediation steps.
- Prefer null or [] over guessing.

Return this shape:
{
  "agent_brief": {
    "past_current_workflow_summary": "string|null",
    "error_theme": "string|null",
    "fix_theme": "string|null",
    "escalation_theme": "string|null",
    "related_failure_pattern": "string|null",
    "current_workflow_takeaway": "string|null",
    "recommended_current_checks": ["string"],
    "unknowns": ["string"]
  },
  "ticket_text": "string|null"
}`

const (
	defaultNodeWorkflowHistoryLimit        = 5
	maxNodeWorkflowHistoryLimit            = 10
	defaultNodeWorkflowHistoryLookbackDays = 14
	maxNodeWorkflowHistoryLookbackDays     = 90
)

type nodeWorkflowHistoryArgs struct {
	NodeID            string
	Limit             int
	LookbackDays      int
	IncludeCurrent    bool
	ShowEvidence      bool
	CurrentWorkflowID string
	CurrentRunID      string
	Now               time.Time
}

type nodeWorkflowHistoryResult struct {
	Summary map[string]any
}

type nodeWorkflowRef struct {
	NodeID        string
	WorkflowRunID int64
	WorkflowID    string
	RunID         string
	BreakfixID    int
	OccurredAt    time.Time
	TriageClass   string
	DrainReason   string
	IsCurrent     bool
}

type nodeWorkflowSignal struct {
	nodeWorkflowRef
	Signal map[string]any
}

type nodeWorkflowHistoryPacket struct {
	NodeID       string           `json:"node_id"`
	LookbackDays int              `json:"lookback_days"`
	Limit        int              `json:"limit"`
	Workflows    []map[string]any `json:"workflows"`
}

func (mod *Module) summarizeNodeWorkflowHistoryActivity(ctx context.Context, args nodeWorkflowHistoryArgs) (*nodeWorkflowHistoryResult, error) {
	args = normalizeNodeWorkflowHistoryArgs(args)
	refs, err := mod.loadNodeWorkflowHistoryRefs(ctx, args)
	if err != nil {
		return nil, err
	}

	signals := make([]nodeWorkflowSignal, 0, len(refs))
	for _, ref := range refs {
		signal, signalErr := mod.buildCausalWorkflowSignal(ctx, causalWorkflowSignalArgs{
			WorkflowRunID: ref.WorkflowRunID,
			WorkflowID:    ref.WorkflowID,
			RunID:         ref.RunID,
			ShowEvidence:  args.ShowEvidence,
		})
		if signalErr != nil {
			return nil, fmt.Errorf("build causal workflow signal for %s/%s: %w", ref.WorkflowID, ref.RunID, signalErr)
		}
		signals = append(signals, nodeWorkflowSignal{
			nodeWorkflowRef: ref,
			Signal:          signal,
		})
	}

	summary, err := mod.extractNodeWorkflowHistorySummary(ctx, args, signals)
	if err != nil {
		return nil, err
	}
	return &nodeWorkflowHistoryResult{Summary: summary}, nil
}

func (mod *Module) loadNodeWorkflowHistoryRefs(ctx context.Context, args nodeWorkflowHistoryArgs) ([]nodeWorkflowRef, error) {
	if mod.dbPool == nil {
		return nil, fmt.Errorf("database pool is not configured")
	}
	args = normalizeNodeWorkflowHistoryArgs(args)
	if args.NodeID == "" {
		return nil, fmt.Errorf("node_id is required")
	}

	rows, err := mod.dbPool.Query(ctx, `
		WITH workflow_records AS (
			SELECT
				h.id,
				h.hostname,
				COALESCE(r.id, 0) AS workflow_run_id,
				h.workflow_id,
				h.run_id,
				h.breakfix_id,
				h.occurred_at,
				COALESCE(h.tags->>'triage_class', '') AS triage_class,
				COALESCE(h.tags->>'reason', '') AS drain_reason
			FROM node_history h
			LEFT JOIN script_workflow_runs r
			  ON r.tenant_uuid = h.tenant_uuid
			 AND r.workflow_id = h.workflow_id
			 AND r.run_id = h.run_id
			WHERE h.tenant_uuid = @tenant_uuid
			  AND h.hostname = @node_id
			  AND h.workflow_id != ''
			  AND h.run_id != ''
			  AND h.occurred_at >= @from_time
		),
		latest_workflow_records AS (
			SELECT DISTINCT ON (workflow_id, run_id)
				hostname,
				workflow_run_id,
				workflow_id,
				run_id,
				breakfix_id,
				occurred_at,
				triage_class,
				drain_reason
			FROM workflow_records
			ORDER BY workflow_id, run_id, occurred_at DESC, id DESC
		),
		trigger_workflow_records AS (
			SELECT DISTINCT ON (workflow_id, run_id)
				workflow_id,
				run_id,
				COALESCE(tags->>'triage_class', '') AS triage_class,
				COALESCE(tags->>'reason', '') AS drain_reason
			FROM node_history
			WHERE tenant_uuid = @tenant_uuid
			  AND hostname = @node_id
			  AND workflow_id != ''
			  AND run_id != ''
			  AND event_type = @entered_breakfix
			ORDER BY workflow_id, run_id, occurred_at ASC, id ASC
		)
		SELECT
			latest.hostname,
			latest.workflow_run_id,
			latest.workflow_id,
			latest.run_id,
			latest.breakfix_id,
			latest.occurred_at,
			COALESCE(NULLIF(trigger.triage_class, ''), latest.triage_class),
			COALESCE(NULLIF(trigger.drain_reason, ''), latest.drain_reason)
		FROM latest_workflow_records latest
		LEFT JOIN trigger_workflow_records trigger USING (workflow_id, run_id)
		ORDER BY latest.occurred_at DESC, latest.workflow_id DESC, latest.run_id DESC
		LIMIT @limit
	`, tenantWorkflowArgs(ctx, pgx.NamedArgs{
		"node_id":          args.NodeID,
		"from_time":        args.Now.Add(-time.Duration(args.LookbackDays) * 24 * time.Hour),
		"limit":            args.Limit,
		"entered_breakfix": history.ENTERED_BREAKFIX,
	}))
	if err != nil {
		return nil, fmt.Errorf("query node workflow history: %w", err)
	}
	defer rows.Close()

	refs := make([]nodeWorkflowRef, 0, args.Limit)
	for rows.Next() {
		var ref nodeWorkflowRef
		if err := rows.Scan(
			&ref.NodeID,
			&ref.WorkflowRunID,
			&ref.WorkflowID,
			&ref.RunID,
			&ref.BreakfixID,
			&ref.OccurredAt,
			&ref.TriageClass,
			&ref.DrainReason,
		); err != nil {
			return nil, fmt.Errorf("scan node workflow history: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate node workflow history: %w", err)
	}
	return mergeCurrentWorkflowRef(args, refs), nil
}

func (mod *Module) extractNodeWorkflowHistorySummary(ctx context.Context, args nodeWorkflowHistoryArgs, signals []nodeWorkflowSignal) (map[string]any, error) {
	args = normalizeNodeWorkflowHistoryArgs(args)
	if len(signals) == 0 {
		return emptyNodeWorkflowHistorySummary(args), nil
	}
	if mod.llm == nil {
		return nil, fmt.Errorf("llm module is not configured")
	}

	packet := nodeWorkflowHistoryPacket{
		NodeID:       args.NodeID,
		LookbackDays: args.LookbackDays,
		Limit:        args.Limit,
		Workflows:    nodeWorkflowSignalsForLLM(signals),
	}
	evidence, err := json.Marshal(packet)
	if err != nil {
		return nil, fmt.Errorf("marshal node workflow history packet: %w", err)
	}

	userPrompt := fmt.Sprintf("Summarize this node workflow history for a recidivism agent.\n\nEvidence packet:\n\n%s", evidence)
	debugInput := map[string]any{
		"caller_name":     "analysis.summarizeNodeWorkflowHistory",
		"system_prompt":   nodeWorkflowHistorySystemPrompt,
		"user_prompt":     userPrompt,
		"evidence_packet": packet,
	}

	response, err := mod.llm.Chat(ctx, llm.ChatArgs{
		Messages: []llm.Message{
			{Role: "system", Content: nodeWorkflowHistorySystemPrompt},
			{Role: "user", Content: userPrompt},
		},
		CallerName: "analysis.summarizeNodeWorkflowHistory",
		Capability: mod.config.DefaultCapability,
		Model:      mod.config.DefaultModel,
	})
	if err != nil {
		return nil, fmt.Errorf("summarize node workflow history: %w", err)
	}

	parsed, err := parseNodeWorkflowHistorySummaryJSON(response.Response)
	if err != nil {
		return nil, err
	}
	summary := canonicalNodeWorkflowHistorySummary(args, signals, parsed)
	if args.ShowEvidence {
		summary["evidence"] = nodeWorkflowHistoryEvidence(signals, debugInput)
	}
	return summary, nil
}

func normalizeNodeWorkflowHistoryArgs(args nodeWorkflowHistoryArgs) nodeWorkflowHistoryArgs {
	args.NodeID = strings.TrimSpace(args.NodeID)
	args.CurrentWorkflowID = strings.TrimSpace(args.CurrentWorkflowID)
	args.CurrentRunID = strings.TrimSpace(args.CurrentRunID)
	if args.Limit <= 0 {
		args.Limit = defaultNodeWorkflowHistoryLimit
	}
	if args.Limit > maxNodeWorkflowHistoryLimit {
		args.Limit = maxNodeWorkflowHistoryLimit
	}
	if args.LookbackDays <= 0 {
		args.LookbackDays = defaultNodeWorkflowHistoryLookbackDays
	}
	if args.LookbackDays > maxNodeWorkflowHistoryLookbackDays {
		args.LookbackDays = maxNodeWorkflowHistoryLookbackDays
	}
	if args.Now.IsZero() {
		args.Now = time.Now().UTC()
	}
	return args
}

func mergeCurrentWorkflowRef(args nodeWorkflowHistoryArgs, refs []nodeWorkflowRef) []nodeWorkflowRef {
	if !args.IncludeCurrent || args.CurrentWorkflowID == "" || args.CurrentRunID == "" {
		return trimNodeWorkflowRefs(refs, args.Limit)
	}

	out := make([]nodeWorkflowRef, 0, min(args.Limit, len(refs)+1))
	currentFound := false
	for _, ref := range refs {
		if ref.WorkflowID == args.CurrentWorkflowID && ref.RunID == args.CurrentRunID {
			ref.IsCurrent = true
			out = append(out, ref)
			currentFound = true
			break
		}
	}
	if !currentFound {
		out = append(out, nodeWorkflowRef{
			NodeID:     args.NodeID,
			WorkflowID: args.CurrentWorkflowID,
			RunID:      args.CurrentRunID,
			OccurredAt: args.Now,
			IsCurrent:  true,
		})
	}
	for _, ref := range refs {
		if ref.WorkflowID == args.CurrentWorkflowID && ref.RunID == args.CurrentRunID {
			continue
		}
		out = append(out, ref)
		if len(out) >= args.Limit {
			break
		}
	}
	return trimNodeWorkflowRefs(out, args.Limit)
}

func trimNodeWorkflowRefs(refs []nodeWorkflowRef, limit int) []nodeWorkflowRef {
	if limit <= 0 || len(refs) <= limit {
		return refs
	}
	return refs[:limit]
}

func nodeWorkflowSignalsForLLM(signals []nodeWorkflowSignal) []map[string]any {
	out := make([]map[string]any, 0, len(signals))
	for _, signal := range signals {
		out = append(out, nodeWorkflowSignalOutput(signal, true))
	}
	return out
}

func nodeWorkflowSignalOutput(signal nodeWorkflowSignal, includeSignal bool) map[string]any {
	out := map[string]any{
		"node_id":      signal.NodeID,
		"workflow_id":  signal.WorkflowID,
		"run_id":       signal.RunID,
		"breakfix_id":  signal.BreakfixID,
		"occurred_at":  signal.OccurredAt.UTC().Format(time.RFC3339),
		"triage_class": nullableString(signal.TriageClass),
		"drain_reason": nullableString(signal.DrainReason),
		"is_current":   signal.IsCurrent,
	}
	if includeSignal {
		out["signal"] = workflowSignalWithoutDebugEvidence(signal.Signal)
	}
	return out
}

func workflowSignalWithoutDebugEvidence(signal map[string]any) map[string]any {
	out, _ := copyMap(signal).(map[string]any)
	if out == nil {
		return map[string]any{}
	}
	delete(out, "debug_evidence")
	return out
}

func nodeWorkflowHistoryEvidence(signals []nodeWorkflowSignal, summaryInput map[string]any) []any {
	out := make([]any, 0, len(signals)+1)
	for _, signal := range signals {
		out = append(out, workflowSignalLLMInputs(signal.Signal)...)
	}
	out = append(out, summaryInput)
	return out
}

func workflowSignalLLMInputs(signal map[string]any) []any {
	debugEvidence, ok := signal["debug_evidence"].(map[string]any)
	if !ok {
		return nil
	}

	out := make([]any, 0)
	for _, item := range valueOrEmptyArray(debugEvidence["agent_packets"]) {
		if copied, ok := copyMap(item).(map[string]any); ok {
			out = append(out, copied)
		}
	}
	if workflowInput, ok := copyMap(debugEvidence["workflow_input"]).(map[string]any); ok {
		out = append(out, workflowInput)
	}
	return out
}

func parseNodeWorkflowHistorySummaryJSON(response string) (map[string]any, error) {
	body := strings.TrimSpace(response)
	if !strings.HasPrefix(body, "{") || !strings.HasSuffix(body, "}") {
		return nil, fmt.Errorf("node workflow history summary response is not a JSON object: %q", shortResponse(response))
	}

	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	var out map[string]any
	if err := decoder.Decode(&out); err != nil {
		return nil, fmt.Errorf("parse node workflow history summary JSON: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("node workflow history summary response contains multiple JSON values")
		}
		return nil, fmt.Errorf("parse node workflow history summary JSON: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("node workflow history summary JSON object is empty")
	}

	parsed, ok := normalizeWorkflowSignalJSON(out).(map[string]any)
	if !ok {
		return nil, fmt.Errorf("node workflow history summary JSON has unexpected type %T", out)
	}
	parsed, ok = normalizeWorkflowSignalOutput(parsed).(map[string]any)
	if !ok {
		return nil, fmt.Errorf("normalized node workflow history summary has unexpected type %T", out)
	}
	return parsed, nil
}

func canonicalNodeWorkflowHistorySummary(args nodeWorkflowHistoryArgs, signals []nodeWorkflowSignal, parsed map[string]any) map[string]any {
	workflows := make([]any, 0, len(signals))
	for _, signal := range signals {
		workflows = append(workflows, nodeWorkflowSignalOutput(signal, true))
	}
	return map[string]any{
		"node_id":        args.NodeID,
		"lookback_days":  args.LookbackDays,
		"limit":          args.Limit,
		"workflow_count": len(signals),
		"agent_brief":    canonicalNodeWorkflowAgentBrief(parsed["agent_brief"]),
		"ticket_text":    nullableString(firstString(parsed["ticket_text"])),
		"workflows":      workflows,
	}
}

func canonicalNodeWorkflowAgentBrief(value any) map[string]any {
	brief, _ := value.(map[string]any)
	if brief == nil {
		brief = map[string]any{}
	}
	return map[string]any{
		"past_current_workflow_summary": nullableString(firstString(brief["past_current_workflow_summary"], brief["story"], brief["summary"])),
		"error_theme":                   nullableString(firstString(brief["error_theme"])),
		"fix_theme":                     nullableString(firstString(brief["fix_theme"])),
		"escalation_theme":              nullableString(firstString(brief["escalation_theme"])),
		"related_failure_pattern":       nullableString(firstString(brief["related_failure_pattern"], brief["related_failures"])),
		"current_workflow_takeaway":     nullableString(firstString(brief["current_workflow_takeaway"])),
		"recommended_current_checks":    valueOrEmptyArray(brief["recommended_current_checks"]),
		"unknowns":                      valueOrEmptyArray(brief["unknowns"]),
	}
}

func emptyNodeWorkflowHistorySummary(args nodeWorkflowHistoryArgs) map[string]any {
	return map[string]any{
		"node_id":        args.NodeID,
		"lookback_days":  args.LookbackDays,
		"limit":          args.Limit,
		"workflow_count": 0,
		"agent_brief":    canonicalNodeWorkflowAgentBrief(nil),
		"ticket_text":    nil,
		"workflows":      []any{},
	}
}
