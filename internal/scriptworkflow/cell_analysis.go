// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// CellEvent is a simplified, serialization-friendly event for per-cell REPL timeline rendering.
type CellEvent struct {
	// TemporalTimestamp is the workflow clock time (workflow.Now()). It matches the
	// timestamps embedded by the replay interceptor, so it is used to compute the
	// FilterByTimeRange window when a cell timeline is requested.
	TemporalTimestamp time.Time `json:"temporal_timestamp"`
	EventType         EventType `json:"event_type"` // EventTypeFunctionCall, EventTypeFunctionReturn, EventTypeFunctionError
	FunctionName      string    `json:"function_name"`
	Position          string    `json:"position,omitempty"`
	ErrorMessage      string    `json:"error,omitempty"`
}

// CellAnalysisHooks captures function call/return events during a single REPL cell execution.
// Install PreCallHook and PostCallHook via scriptrt.WithFunctionHooks / scriptrt.WithFunctionReturnHooks,
// then retrieve the collected events via Events() after execution completes.
type CellAnalysisHooks struct {
	events []CellEvent

	PreCallHook  scriptrt.FunctionHook
	PostCallHook scriptrt.FunctionReturnHook
}

func NewCellAnalysisHooks() *CellAnalysisHooks {
	h := &CellAnalysisHooks{}

	h.PreCallHook = func(fnName string, thread *starlark.Thread, args starlark.Tuple, kwargs []starlark.Tuple, position string) error {
		h.events = append(h.events, CellEvent{
			TemporalTimestamp: temporalTimestamp(thread),
			EventType:         EventTypeFunctionCall,
			FunctionName:      fnName,
			Position:          position,
		})
		return nil
	}

	h.PostCallHook = func(fnName string, thread *starlark.Thread, _ starlark.Value, funcErr error) {
		eventType := EventTypeFunctionReturn
		errMsg := ""
		if funcErr != nil {
			eventType = EventTypeFunctionError
			errMsg = funcErr.Error()
		}
		h.events = append(h.events, CellEvent{
			TemporalTimestamp: temporalTimestamp(thread),
			EventType:         eventType,
			FunctionName:      fnName,
			ErrorMessage:      errMsg,
		})
	}

	return h
}

func (h *CellAnalysisHooks) Events() []CellEvent {
	return h.events
}

// temporalTimestamp returns workflow.Now() from the Starlark thread's Temporal context.
// Zero when no workflow context is available (e.g. in tests).
func temporalTimestamp(thread *starlark.Thread) time.Time {
	if thread != nil {
		if wctx, ok := scriptrt.TemporalWorkflowContextFromThread(thread); ok {
			return workflow.Now(wctx)
		}
	}
	return time.Time{}
}
