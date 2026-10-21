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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type failingAnalysisWriter struct {
	remaining int
}

func (w *failingAnalysisWriter) Write(data []byte) (int, error) {
	if w.remaining <= 0 {
		return 0, io.ErrClosedPipe
	}
	if len(data) > w.remaining {
		written := w.remaining
		w.remaining = 0
		return written, io.ErrClosedPipe
	}
	w.remaining -= len(data)
	return len(data), nil
}

func TestAnalysisSpoolIsPrivateAndRemoved(t *testing.T) {
	log := NewAnalysisLog()
	if err := log.configureSpool(t.TempDir(), DefaultAnalysisMaxSpoolBytes); err != nil {
		t.Fatalf("configure spool: %v", err)
	}
	log.AppendFunctionCall("main", []any{"input"}, nil, "workflow.star:1:1")
	if log.appendErr != nil {
		t.Fatalf("append event: %v", log.appendErr)
	}
	path := log.spool.path
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat spool: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("spool permissions = %o, want 600", got)
	}
	if err := log.Close(); err != nil {
		t.Fatalf("close analysis log: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spool still exists after close: %v", err)
	}
}

func TestAnalysisSpoolCleanupCanRetry(t *testing.T) {
	log := NewAnalysisLog()
	if err := log.configureSpool(t.TempDir(), DefaultAnalysisMaxSpoolBytes); err != nil {
		t.Fatalf("configure spool: %v", err)
	}
	log.AppendFunctionCall("main", []any{"input"}, nil, "workflow.star:1:1")
	if log.appendErr != nil {
		t.Fatalf("append event: %v", log.appendErr)
	}

	path := log.spool.path
	if err := os.Remove(path); err != nil {
		t.Fatalf("unlink open spool: %v", err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatalf("create removal blocker: %v", err)
	}
	blocker := filepath.Join(path, "blocker")
	if err := os.WriteFile(blocker, []byte("block"), 0o600); err != nil {
		t.Fatalf("write removal blocker: %v", err)
	}

	if err := log.Close(); err == nil {
		t.Fatal("close succeeded while spool path could not be removed")
	}
	if log.spool == nil || log.spool.path != path {
		t.Fatal("failed cleanup discarded the spool path")
	}

	if err := os.Remove(blocker); err != nil {
		t.Fatalf("remove blocker: %v", err)
	}
	if err := log.Close(); err != nil {
		t.Fatalf("retry close: %v", err)
	}
	if log.spool != nil {
		t.Fatal("successful cleanup retained the spool")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spool path still exists after retry: %v", err)
	}
}

func TestAnalysisSpoolRejectsTotalSizeOverflow(t *testing.T) {
	log := NewAnalysisLog()
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Errorf("close analysis log: %v", err)
		}
	})
	if err := log.configureSpool(t.TempDir(), 512); err != nil {
		t.Fatalf("configure spool: %v", err)
	}
	for log.appendErr == nil {
		log.AppendFunctionCall("bounded", []any{strings.Repeat("x", 100)}, nil, "workflow.star:1:1")
	}
	if !strings.Contains(log.appendErr.Error(), "spool would exceed") {
		t.Fatalf("append error = %v, want spool size limit", log.appendErr)
	}
	if got := log.SerializedBytes(); got > 512 {
		t.Fatalf("serialized bytes = %d, want at most 512", got)
	}
}

func TestAnalysisSpoolStreamsCompatibleJSON(t *testing.T) {
	log := NewAnalysisLog()
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Errorf("close analysis log: %v", err)
		}
	})
	startTime := time.Date(2026, time.July, 16, 1, 2, 3, 0, time.UTC)
	closeTime := startTime.Add(5 * time.Minute)
	log.ScriptID = "script-id"
	log.ScriptName = "script-name"
	log.ScriptBody = "def workflow():\n    return 'done'\n"
	log.WorkflowName = "workflow"
	log.WorkflowStatus = "Completed"
	log.WorkflowStartTime = startTime
	log.WorkflowCloseTime = closeTime
	log.WorkflowExecutionInfo = map[string]any{
		"workflow_id": "workflow-id",
		"run_id":      "run-id",
		"is_running":  false,
	}
	call := log.AppendFunctionCall("main", []any{"input"}, nil, "workflow.star:1:1")
	ret := NewFunctionReturnEvent("main", []any{"output"})
	ret.Details.FunctionCallSequenceID = call.GetSequenceID()
	log.AppendTypedEvent(ret)

	var output bytes.Buffer
	if err := log.WriteJSON(&output); err != nil {
		t.Fatalf("write analysis JSON: %v", err)
	}
	var response struct {
		Events                []json.RawMessage `json:"events"`
		ScriptID              string            `json:"script_id"`
		ScriptName            string            `json:"script_name"`
		ScriptBody            string            `json:"script_body"`
		WorkflowName          string            `json:"workflow_name"`
		WorkflowStatus        string            `json:"workflow_status"`
		WorkflowStartTime     time.Time         `json:"workflow_start_time"`
		WorkflowCloseTime     time.Time         `json:"workflow_close_time"`
		WorkflowExecutionInfo map[string]any    `json:"workflow_execution_info"`
	}
	if err := json.Unmarshal(output.Bytes(), &response); err != nil {
		t.Fatalf("decode analysis JSON: %v\n%s", err, output.Bytes())
	}
	if len(response.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(response.Events))
	}
	if response.ScriptID != log.ScriptID || response.ScriptName != log.ScriptName || response.ScriptBody != log.ScriptBody {
		t.Errorf("script metadata = (%q, %q, %q), want (%q, %q, %q)", response.ScriptID, response.ScriptName, response.ScriptBody, log.ScriptID, log.ScriptName, log.ScriptBody)
	}
	if response.WorkflowName != log.WorkflowName || response.WorkflowStatus != log.WorkflowStatus {
		t.Errorf("workflow metadata = (%q, %q), want (%q, %q)", response.WorkflowName, response.WorkflowStatus, log.WorkflowName, log.WorkflowStatus)
	}
	if !response.WorkflowStartTime.Equal(startTime) || !response.WorkflowCloseTime.Equal(closeTime) {
		t.Errorf("workflow times = (%v, %v), want (%v, %v)", response.WorkflowStartTime, response.WorkflowCloseTime, startTime, closeTime)
	}
	if response.WorkflowExecutionInfo["workflow_id"] != "workflow-id" || response.WorkflowExecutionInfo["run_id"] != "run-id" || response.WorkflowExecutionInfo["is_running"] != false {
		t.Errorf("workflow execution info = %#v", response.WorkflowExecutionInfo)
	}
	wantCall, err := json.Marshal(call)
	if err != nil {
		t.Fatalf("marshal call: %v", err)
	}
	if !bytes.Equal(response.Events[0], wantCall) {
		t.Fatalf("call JSON differs\ngot:  %s\nwant: %s", response.Events[0], wantCall)
	}
	wantReturn, err := json.Marshal(ret)
	if err != nil {
		t.Fatalf("marshal return: %v", err)
	}
	if !bytes.Equal(response.Events[1], wantReturn) {
		t.Fatalf("return JSON differs\ngot:  %s\nwant: %s", response.Events[1], wantReturn)
	}
}

func TestAnalysisSpoolResolvesChildWorkflowExecutionInfo(t *testing.T) {
	log := NewAnalysisLog()
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Errorf("close analysis log: %v", err)
		}
	})
	start := NewChildWorkflowStartEvent("child", "", nil)
	log.AppendTypedEvent(start)
	log.updateChildWorkflowExecution(start.GetSequenceID(), "child-id", "child-run")

	events, err := log.ReadEvents()
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	child, ok := events[0].(*ChildWorkflowStartEvent)
	if !ok {
		t.Fatalf("event type = %T, want ChildWorkflowStartEvent", events[0])
	}
	if child.Details.WorkflowID != "child-id" || child.Details.RunID != "child-run" {
		t.Fatalf("child execution = (%q, %q)", child.Details.WorkflowID, child.Details.RunID)
	}
}

func TestAnalysisSpoolSupportsLargeChildWorkflowHistories(t *testing.T) {
	log := NewAnalysisLog()
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Errorf("close analysis log: %v", err)
		}
	})

	const childCount = 4097
	for range childCount {
		start := NewChildWorkflowStartEvent("child", "", nil)
		log.AppendTypedEvent(start)
		log.updateChildWorkflowExecution(start.GetSequenceID(), "child-id", "child-run")
	}

	if log.appendErr != nil {
		t.Fatalf("append child workflows: %v", log.appendErr)
	}
	if got := len(log.childUpdates); got != childCount {
		t.Fatalf("child correlations = %d, want %d", got, childCount)
	}
}

func TestAnalysisSpoolCapturesScriptMetadataIncrementally(t *testing.T) {
	log := NewAnalysisLog()
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Errorf("close analysis log: %v", err)
		}
	})
	log.AppendTypedEvent(NewActivityCompleteEvent("get-script", map[string]any{
		"Script": map[string]any{
			"id":       "script-id",
			"name":     "script.star",
			"contents": "def main(): pass",
		},
	}))

	if got, err := log.GetScriptID(); err != nil || got != "script-id" {
		t.Fatalf("script ID = %q, %v", got, err)
	}
	if got, err := log.GetScriptName(); err != nil || got != "script.star" {
		t.Fatalf("script name = %q, %v", got, err)
	}
	if got, err := log.GetScriptBody(); err != nil || got != "def main(): pass" {
		t.Fatalf("script body = %q, %v", got, err)
	}
}

func TestAnalysisSpoolScanHonorsCancellation(t *testing.T) {
	log := NewAnalysisLog()
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Errorf("close analysis log: %v", err)
		}
	})
	for range 3 {
		log.AppendFunctionCall("main", nil, nil, "workflow.star:1:1")
	}

	ctx, cancel := context.WithCancel(t.Context())
	callbacks := 0
	err := log.ForEachEventContext(ctx, func(Event, json.RawMessage) error {
		callbacks++
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("scan error = %v, want context cancellation", err)
	}
	if callbacks != 1 {
		t.Fatalf("callbacks = %d, want 1", callbacks)
	}
}

func TestAnalysisSpoolCleanupAfterStreamFailure(t *testing.T) {
	log := NewAnalysisLog()
	log.AppendFunctionCall("main", []any{"input"}, nil, "workflow.star:1:1")
	path := log.spool.path

	err := log.WriteJSON(&failingAnalysisWriter{remaining: 20})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("stream error = %v, want closed pipe", err)
	}
	if err := log.Close(); err != nil {
		t.Fatalf("close analysis log: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("spool still exists after stream failure cleanup: %v", err)
	}
}
