// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package replserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptworkflow"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func (rs *REPLServer) getCellAnalysisHandler(w http.ResponseWriter, r *http.Request) {
	workflowID := r.URL.Query().Get("workflow_id")
	messageID := r.URL.Query().Get("cell_id")
	if workflowID == "" || messageID == "" {
		writeJSONError(w, "workflow_id and cell_id are required", http.StatusBadRequest)
		return
	}
	if _, ok := rs.describeRunForTenant(w, r, workflowID); !ok {
		return
	}

	messages, err := rs.queryWorkflow(r.Context(), workflowID)
	if err != nil {
		writeJSONError(w, fmt.Sprintf("failed to query workflow: %v", err), http.StatusInternalServerError)
		return
	}

	var cellEvents []scriptworkflow.CellEvent
	var prevCellEnd time.Time
	found := false
	for _, msg := range messages {
		if msg.ID == messageID {
			found = true
			if len(msg.TimelineEvents) > 0 {
				if unmarshalErr := json.Unmarshal(msg.TimelineEvents, &cellEvents); unmarshalErr != nil {
					writeJSONError(w, fmt.Sprintf("failed to parse timeline events: %v", unmarshalErr), http.StatusInternalServerError)
					return
				}
			}
			break
		}
		if len(msg.TimelineEvents) > 0 {
			var prevEvents []scriptworkflow.CellEvent
			if unmarshalErr := json.Unmarshal(msg.TimelineEvents, &prevEvents); unmarshalErr == nil && len(prevEvents) > 0 {
				last := prevEvents[len(prevEvents)-1]
				if !last.TemporalTimestamp.IsZero() && last.TemporalTimestamp.After(prevCellEnd) {
					prevCellEnd = last.TemporalTimestamp
				}
			}
		}
	}

	// Only treat as live if we found the message but it has no recorded events yet.
	// Unknown message IDs get the full unfiltered replay.
	windowStart, windowEnd, live, windowErr := cellTimeWindow(cellEvents, prevCellEnd, time.Now())
	if !found {
		live = false
	}
	if windowErr != nil {
		writeJSONError(w, windowErr.Error(), http.StatusInternalServerError)
		return
	}

	analysisLog, err := rs.replayAndFilterCell(r.Context(), workflowID, windowStart, windowEnd, live)
	if err != nil {
		writeJSONError(w, fmt.Sprintf("failed to replay cell timeline: %v", err), http.StatusInternalServerError)
		return
	}
	defer func() {
		if closeErr := analysisLog.Close(); closeErr != nil {
			slog.Error("failed to remove REPL analysis spool", "error", closeErr)
		}
	}()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := analysisLog.WriteJSON(w); err != nil {
		slog.Error("failed to stream REPL analysis", "error", err)
	}
}

const timeWindowBuffer = 500 * time.Millisecond

func cellTimeWindow(cellEvents []scriptworkflow.CellEvent, prevCellEnd, now time.Time) (windowStart, windowEnd time.Time, live bool, err error) {
	live = len(cellEvents) == 0
	if live {
		windowEnd = now
		if !prevCellEnd.IsZero() {
			windowStart = prevCellEnd.Add(timeWindowBuffer)
		}
		return
	}

	first, last := cellEvents[0], cellEvents[len(cellEvents)-1]
	if first.TemporalTimestamp.IsZero() || last.TemporalTimestamp.IsZero() {
		err = fmt.Errorf("cell events missing TemporalTimestamp: cannot compute filter window")
		return
	}
	windowStart = first.TemporalTimestamp.Add(-timeWindowBuffer)
	windowEnd = last.TemporalTimestamp.Add(timeWindowBuffer)
	return
}

// replayAndFilterCell replays the REPL workflow history up to windowEnd
// and filters events to [windowStart, windowEnd]. If windowStart is zero
// (first live cell), no lower bound is applied.
func (rs *REPLServer) replayAndFilterCell(ctx context.Context, workflowID string, windowStart, windowEnd time.Time, live bool) (*scriptworkflow.AnalysisLog, error) {
	analysisLog := scriptworkflow.NewAnalysisLog()
	fnHook, retHook := scriptworkflow.NewAnalysisHooks(analysisLog)
	replayRunner := *rs.runner
	replayRunner.AnalysisFunctionHook = fnHook
	replayRunner.AnalysisFunctionReturnHook = retHook

	logger := temporallog.NewStructuredLogger(slog.Default())
	_, err := scriptworkflow.ReplayAndAnalyze(
		ctx,
		temporalutil.ClientFromContext(ctx),
		logger,
		rs.rt,
		workflowID,
		"",
		scriptworkflow.WithCutoff(windowEnd),
		scriptworkflow.WithExternalLog(analysisLog),
		scriptworkflow.WithWorkflow(
			GetREPLWorkflow(&replayRunner),
			workflow.RegisterOptions{Name: replWorkflowName},
		),
		scriptworkflow.WithReplayLogging(false),
	)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("replay failed: %w", err), analysisLog.Close())
	}
	return filterCellAnalysisLog(ctx, analysisLog, windowStart, windowEnd, live)
}

func filterCellAnalysisLog(
	ctx context.Context,
	analysisLog *scriptworkflow.AnalysisLog,
	windowStart, windowEnd time.Time,
	live bool,
) (*scriptworkflow.AnalysisLog, error) {
	if windowStart.IsZero() {
		if live {
			analysisLog.WorkflowStatus = "RUNNING"
		}
		return analysisLog, nil
	}

	filtered, filterErr := analysisLog.FilterByTimeRange(ctx, windowStart, windowEnd)
	closeErr := analysisLog.Close()
	if filterErr != nil {
		return nil, errors.Join(fmt.Errorf("failed to filter cell timeline: %w", filterErr), closeErr)
	}
	if closeErr != nil {
		return nil, errors.Join(closeErr, filtered.Close())
	}
	if live {
		filtered.WorkflowStatus = "RUNNING"
	}
	return filtered, nil
}
