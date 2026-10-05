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
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	llmSummaryKindAgentSubgraphSignal = "agent_subgraph_signal"
	llmSummaryKindWorkflowSignal      = "workflow_signal"

	agentSubgraphSignalCacheVersion = "agent_subgraph_signal:v1"
	workflowSignalCacheVersion      = "workflow_signal:v1"
)

type llmSummaryCacheKey struct {
	workflowRunID int64
	summaryKind   string
	subjectRunID  int64
	version       string
}

func (mod *Module) loadLLMSummaryCache(ctx context.Context, key llmSummaryCacheKey) (map[string]any, bool, error) {
	if mod.dbPool == nil {
		return nil, false, nil
	}

	var raw string
	err := mod.dbPool.QueryRow(ctx, `
		SELECT c.result::text
		FROM analysis_llm_summary_cache c
		INNER JOIN script_workflow_runs r ON r.id = c.workflow_run_id
		WHERE r.tenant_uuid = @tenant_uuid
		  AND c.workflow_run_id = @workflow_run_id
		  AND c.summary_kind = @summary_kind
		  AND c.subject_run_id = @subject_run_id
		  AND c.version = @version
	`, tenantWorkflowArgs(ctx, pgx.NamedArgs{
		"workflow_run_id": key.workflowRunID,
		"summary_kind":    key.summaryKind,
		"subject_run_id":  key.subjectRunID,
		"version":         key.version,
	})).Scan(&raw)
	if err == pgx.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("load llm summary cache %s/%d: %w", key.summaryKind, key.subjectRunID, err)
	}

	var result any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		return nil, false, fmt.Errorf("parse llm summary cache %s/%d: %w", key.summaryKind, key.subjectRunID, err)
	}
	normalized, ok := normalizeWorkflowSignalJSON(result).(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("parse llm summary cache %s/%d: unexpected %T", key.summaryKind, key.subjectRunID, result)
	}
	return normalized, true, nil
}

func (mod *Module) storeLLMSummaryCache(ctx context.Context, key llmSummaryCacheKey, result map[string]any) error {
	if mod.dbPool == nil {
		return nil
	}

	raw, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("marshal llm summary cache %s/%d: %w", key.summaryKind, key.subjectRunID, err)
	}
	tag, err := mod.dbPool.Exec(ctx, `
		INSERT INTO analysis_llm_summary_cache (
			workflow_run_id, summary_kind, subject_run_id, version, result
		)
		SELECT
			@workflow_run_id, @summary_kind, @subject_run_id, @version, @result::jsonb
		FROM script_workflow_runs
		WHERE id = @workflow_run_id
		  AND tenant_uuid = @tenant_uuid
		ON CONFLICT (workflow_run_id, summary_kind, subject_run_id, version) DO UPDATE SET
			result = EXCLUDED.result,
			updated_at = NOW()
	`, tenantWorkflowArgs(ctx, pgx.NamedArgs{
		"workflow_run_id": key.workflowRunID,
		"summary_kind":    key.summaryKind,
		"subject_run_id":  key.subjectRunID,
		"version":         key.version,
		"result":          string(raw),
	}))
	if err != nil {
		return fmt.Errorf("store llm summary cache %s/%d: %w", key.summaryKind, key.subjectRunID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("store llm summary cache %s/%d: workflow run %d not found", key.summaryKind, key.subjectRunID, key.workflowRunID)
	}
	return nil
}

func llmSummaryCacheableStatus(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "COMPLETED", "FAILED", "TERMINATED", "CANCELED", "CANCELLED", "TIMED_OUT", "TIMEOUT", "CONTINUED_AS_NEW", "EXPIRED", "ERROR":
		return true
	default:
		return false
	}
}

func workflowSignalCacheKey(workflow CausalWorkflowRef) (llmSummaryCacheKey, bool) {
	if workflow.WorkflowRunID <= 0 || !llmSummaryCacheableStatus(workflow.Status) {
		return llmSummaryCacheKey{}, false
	}
	return llmSummaryCacheKey{
		workflowRunID: workflow.WorkflowRunID,
		summaryKind:   llmSummaryKindWorkflowSignal,
		subjectRunID:  workflow.WorkflowRunID,
		version:       workflowSignalCacheVersion,
	}, true
}

func agentSubgraphSignalCacheKey(workflowRunID int64, subgraph CausalSubgraph) (llmSummaryCacheKey, bool) {
	if workflowRunID <= 0 || subgraph.AgentRun.ID <= 0 || !llmSummaryCacheableStatus(subgraph.AgentRun.Status) {
		return llmSummaryCacheKey{}, false
	}
	return llmSummaryCacheKey{
		workflowRunID: workflowRunID,
		summaryKind:   llmSummaryKindAgentSubgraphSignal,
		subjectRunID:  subgraph.AgentRun.ID,
		version:       agentSubgraphSignalCacheVersion,
	}, true
}
