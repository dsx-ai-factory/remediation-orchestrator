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
	"encoding/json"
	"fmt"
	"time"
)

// Event is the interface that all analysis events must implement.
type Event interface {
	GetSequenceID() int
	GetType() EventType
	GetTiming() *TemporalTimingInfo
	SetSequenceID(int)
	SetTiming(*TemporalTimingInfo)
}

// EventWrapper provides common fields and behavior for all event types.
type EventWrapper[T any] struct {
	SequenceID int                 `json:"sequence_id"`
	Type       EventType           `json:"type"`
	Details    T                   `json:"details"`
	Timing     *TemporalTimingInfo `json:"timing,omitempty"`
}

func (e *EventWrapper[T]) GetSequenceID() int              { return e.SequenceID }
func (e *EventWrapper[T]) GetType() EventType              { return e.Type }
func (e *EventWrapper[T]) GetTiming() *TemporalTimingInfo  { return e.Timing }
func (e *EventWrapper[T]) SetSequenceID(id int)            { e.SequenceID = id }
func (e *EventWrapper[T]) SetTiming(t *TemporalTimingInfo) { e.Timing = t }

// These match the exact JSON structure we currently produce

// FunctionCallDetails captures a Starlark function invocation.
// Return values and errors are stored in separate event types to avoid
// redundancy and handle async/error scenarios correctly.
type FunctionCallDetails struct {
	FunctionName string         `json:"functionName"`
	Args         []any          `json:"args"`
	Kwargs       map[string]any `json:"kwargs,omitempty"`
	Position     string         `json:"position,omitempty"`
	Timestamp    time.Time      `json:"timestamp,omitempty"`
}

// FunctionReturnDetails captures a successful function return.
type FunctionReturnDetails struct {
	FunctionName           string `json:"functionName"`
	Result                 []any  `json:"result"`
	FunctionCallSequenceID int    `json:"functionCallSequenceID,omitempty"` // Links to originating call
}

// FunctionErrorDetails captures a function error.
// Multiple functions in a call stack may emit errors during unwinding.
type FunctionErrorDetails struct {
	FunctionName           string `json:"functionName"`
	Error                  string `json:"error"`
	FunctionCallSequenceID int    `json:"functionCallSequenceID,omitempty"` // Links to originating call
}

// ActivityStartDetails captures a Temporal activity invocation.
type ActivityStartDetails struct {
	ActivityType string `json:"activityType"`
	Args         []any  `json:"args"`
}

type ActivityCompleteDetails struct {
	ActivityType            string         `json:"activityType"`
	Result                  map[string]any `json:"result,omitempty"`
	ActivityStartSequenceID int            `json:"activityStartSequenceID,omitempty"` // Links to originating ActivityStart
}

type ActivityFailDetails struct {
	ActivityType            string `json:"activityType"`
	Error                   string `json:"error"`
	ActivityStartSequenceID int    `json:"activityStartSequenceID,omitempty"` // Links to originating ActivityStart
}

// ChildWorkflowStartDetails captures metadata about a launched child workflow.
type ChildWorkflowStartDetails struct {
	WorkflowType             string `json:"workflowType"`
	WorkflowID               string `json:"workflowId"`
	RunID                    string `json:"runId,omitempty"`
	Args                     []any  `json:"args,omitempty"`
	ParentActivitySequenceID int    `json:"parentActivitySequenceID,omitempty"`
}

// ChildWorkflowCompleteDetails captures a completed child workflow.
type ChildWorkflowCompleteDetails struct {
	WorkflowType                 string         `json:"workflowType"`
	WorkflowID                   string         `json:"workflowId"`
	RunID                        string         `json:"runId"`
	Result                       map[string]any `json:"result,omitempty"`
	ChildWorkflowStartSequenceID int            `json:"childWorkflowStartSequenceID,omitempty"`
}

// ChildWorkflowFailDetails captures a failed child workflow execution.
type ChildWorkflowFailDetails struct {
	WorkflowType                 string `json:"workflowType"`
	WorkflowID                   string `json:"workflowId"`
	RunID                        string `json:"runId"`
	Error                        string `json:"error"`
	ChildWorkflowStartSequenceID int    `json:"childWorkflowStartSequenceID,omitempty"`
}

// OnFailureHandlerStartedDetails captures on_failure handler invocation.
// BailoutTime marks when the interpreter stopped executing the main workflow,
// used to provide timing for incomplete function calls.
type OnFailureHandlerStartedDetails struct {
	ErrorHistory []string  `json:"errorHistory"`
	Error        string    `json:"error"`
	Attempt      int       `json:"attempt"`
	BailoutTime  time.Time `json:"bailoutTime,omitempty"`
}

// FunctionCallEvent is a typed wrapper for function call events
type FunctionCallEvent = EventWrapper[FunctionCallDetails]

// FunctionReturnEvent is a typed wrapper for function return events
type FunctionReturnEvent = EventWrapper[FunctionReturnDetails]

// FunctionErrorEvent is a typed wrapper for function error events
type FunctionErrorEvent = EventWrapper[FunctionErrorDetails]

// ActivityStartEvent is a typed wrapper for activity start events
type ActivityStartEvent = EventWrapper[ActivityStartDetails]

// ActivityCompleteEvent is a typed wrapper for activity complete events
type ActivityCompleteEvent = EventWrapper[ActivityCompleteDetails]

// ActivityFailEvent is a typed wrapper for activity fail events
type ActivityFailEvent = EventWrapper[ActivityFailDetails]

// ChildWorkflowStartEvent is a typed wrapper for child workflow start events
type ChildWorkflowStartEvent = EventWrapper[ChildWorkflowStartDetails]

// ChildWorkflowCompleteEvent is a typed wrapper for child workflow completion events
type ChildWorkflowCompleteEvent = EventWrapper[ChildWorkflowCompleteDetails]

// ChildWorkflowFailEvent is a typed wrapper for child workflow failure events
type ChildWorkflowFailEvent = EventWrapper[ChildWorkflowFailDetails]

// OnFailureHandlerStartedEvent is a typed wrapper for on_failure handler started events
type OnFailureHandlerStartedEvent = EventWrapper[OnFailureHandlerStartedDetails]

func NewFunctionCallEvent(fnName string, args []any, kwargs map[string]any, position string) *FunctionCallEvent {
	return &FunctionCallEvent{
		Type: EventTypeFunctionCall,
		Details: FunctionCallDetails{
			FunctionName: fnName,
			Args:         args,
			Kwargs:       kwargs,
			Position:     position,
		},
	}
}

func NewFunctionReturnEvent(fnName string, result []any) *FunctionReturnEvent {
	return &FunctionReturnEvent{
		Type: EventTypeFunctionReturn,
		Details: FunctionReturnDetails{
			FunctionName: fnName,
			Result:       result,
		},
	}
}

func NewFunctionErrorEvent(fnName string, err string) *FunctionErrorEvent {
	return &FunctionErrorEvent{
		Type: EventTypeFunctionError,
		Details: FunctionErrorDetails{
			FunctionName: fnName,
			Error:        err,
		},
	}
}

func NewActivityStartEvent(activityType string, args []any) *ActivityStartEvent {
	return &ActivityStartEvent{
		Type: EventTypeActivityStart,
		Details: ActivityStartDetails{
			ActivityType: activityType,
			Args:         args,
		},
	}
}

func NewActivityCompleteEvent(activityType string, result map[string]any) *ActivityCompleteEvent {
	return &ActivityCompleteEvent{
		Type: EventTypeActivityComplete,
		Details: ActivityCompleteDetails{
			ActivityType: activityType,
			Result:       result,
		},
	}
}

func NewActivityFailEvent(activityType string, err string) *ActivityFailEvent {
	return &ActivityFailEvent{
		Type: EventTypeActivityFail,
		Details: ActivityFailDetails{
			ActivityType: activityType,
			Error:        err,
		},
	}
}

func NewChildWorkflowStartEvent(workflowType string, workflowID string, args []any) *ChildWorkflowStartEvent {
	return &ChildWorkflowStartEvent{
		Type: EventTypeChildWorkflowStart,
		Details: ChildWorkflowStartDetails{
			WorkflowType: workflowType,
			WorkflowID:   workflowID,
			Args:         args,
		},
	}
}

func NewChildWorkflowCompleteEvent(workflowType string, workflowID string, runID string, result map[string]any) *ChildWorkflowCompleteEvent {
	return &ChildWorkflowCompleteEvent{
		Type: EventTypeChildWorkflowComplete,
		Details: ChildWorkflowCompleteDetails{
			WorkflowType: workflowType,
			WorkflowID:   workflowID,
			RunID:        runID,
			Result:       result,
		},
	}
}

func NewChildWorkflowFailEvent(workflowType string, workflowID string, runID string, errMsg string) *ChildWorkflowFailEvent {
	return &ChildWorkflowFailEvent{
		Type: EventTypeChildWorkflowFail,
		Details: ChildWorkflowFailDetails{
			WorkflowType: workflowType,
			WorkflowID:   workflowID,
			RunID:        runID,
			Error:        errMsg,
		},
	}
}

func NewOnFailureHandlerStartedEvent(errorHistory []string, err string, attempt int, bailoutTime time.Time) *OnFailureHandlerStartedEvent {
	return &OnFailureHandlerStartedEvent{
		Type: OnFailureHandlerStarted,
		Details: OnFailureHandlerStartedDetails{
			ErrorHistory: errorHistory,
			Error:        err,
			Attempt:      attempt,
			BailoutTime:  bailoutTime,
		},
	}
}

func UnmarshalEventJSON(data []byte) (Event, error) {
	var typeCheck struct {
		Type EventType `json:"type"`
	}
	if err := json.Unmarshal(data, &typeCheck); err != nil {
		return nil, err
	}

	switch typeCheck.Type {
	case EventTypeFunctionCall:
		var event FunctionCallEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	case EventTypeFunctionReturn:
		var event FunctionReturnEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	case EventTypeFunctionError:
		var event FunctionErrorEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	case EventTypeActivityStart:
		var event ActivityStartEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	case EventTypeActivityComplete:
		var event ActivityCompleteEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	case EventTypeActivityFail:
		var event ActivityFailEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	case EventTypeChildWorkflowStart:
		var event ChildWorkflowStartEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	case EventTypeChildWorkflowComplete:
		var event ChildWorkflowCompleteEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	case EventTypeChildWorkflowFail:
		var event ChildWorkflowFailEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	case OnFailureHandlerStarted:
		var event OnFailureHandlerStartedEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return nil, err
		}
		return &event, nil

	default:
		return nil, fmt.Errorf("unknown event type: %s", typeCheck.Type)
	}
}
