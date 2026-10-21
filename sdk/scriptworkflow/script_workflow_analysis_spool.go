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
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	// DefaultAnalysisMaxSpoolBytes bounds disk retained by one analysis result.
	DefaultAnalysisMaxSpoolBytes = 2 << 30
	analysisSpoolBufferBytes     = 64 << 10
)

type childWorkflowExecutionInfo struct {
	workflowID string
	runID      string
}

type analysisEventSpool struct {
	path          string
	file          *os.File
	writer        *bufio.Writer
	bytesWritten  int64
	maxSpoolBytes int64
}

func newAnalysisEventSpool(dir string, maxSpoolBytes int64) (*analysisEventSpool, error) {
	file, err := os.CreateTemp(dir, "maestro-analysis-*.ndjson")
	if err != nil {
		return nil, fmt.Errorf("failed to create analysis spool: %w", err)
	}
	return &analysisEventSpool{
		path:          file.Name(),
		file:          file,
		writer:        bufio.NewWriterSize(file, analysisSpoolBufferBytes),
		maxSpoolBytes: maxSpoolBytes,
	}, nil
}

func (s *analysisEventSpool) append(data []byte) error {
	recordBytes := int64(len(data) + 1)
	if s.bytesWritten+recordBytes > s.maxSpoolBytes {
		return fmt.Errorf("analysis spool would exceed the %d-byte limit", s.maxSpoolBytes)
	}
	if _, err := s.writer.Write(data); err != nil {
		return fmt.Errorf("failed to write analysis event: %w", err)
	}
	if err := s.writer.WriteByte('\n'); err != nil {
		return fmt.Errorf("failed to terminate analysis event: %w", err)
	}
	s.bytesWritten += recordBytes
	return nil
}

func (s *analysisEventSpool) flush() error {
	if s == nil || s.writer == nil {
		return nil
	}
	if err := s.writer.Flush(); err != nil {
		return fmt.Errorf("failed to flush analysis spool: %w", err)
	}
	return nil
}

func (s *analysisEventSpool) finalize() error {
	if s == nil || s.file == nil {
		return nil
	}
	flushErr := s.flush()
	closeErr := s.file.Close()
	s.file = nil
	s.writer = nil
	if closeErr != nil {
		closeErr = fmt.Errorf("failed to close analysis spool: %w", closeErr)
	}
	return errors.Join(flushErr, closeErr)
}

func (s *analysisEventSpool) forEachRawEvent(fn func([]byte) error) error {
	if s == nil {
		return nil
	}
	if err := s.flush(); err != nil {
		return err
	}
	file, err := os.Open(s.path)
	if err != nil {
		return fmt.Errorf("failed to open analysis spool: %w", err)
	}
	defer file.Close()

	reader := bufio.NewReaderSize(file, analysisSpoolBufferBytes)
	for {
		record, readErr := reader.ReadBytes('\n')
		if len(record) > 0 {
			record = bytes.TrimSuffix(record, []byte{'\n'})
			if len(record) > 0 {
				if err := fn(record); err != nil {
					return err
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("failed to read analysis spool: %w", readErr)
		}
	}
}

func (s *analysisEventSpool) remove() error {
	if s == nil || s.path == "" {
		return nil
	}
	finalizeErr := s.finalize()
	removeErr := os.Remove(s.path)
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		removeErr = fmt.Errorf("failed to remove analysis spool: %w", removeErr)
	} else {
		removeErr = nil
		s.path = ""
	}
	return errors.Join(finalizeErr, removeErr)
}

func (al *AnalysisLog) configureSpool(dir string, maxSpoolBytes int64) error {
	al.mu.Lock()
	defer al.mu.Unlock()
	if al.eventCount != 0 || al.spool != nil {
		return fmt.Errorf("analysis spool cannot be configured after events are appended")
	}
	if maxSpoolBytes <= 0 {
		return fmt.Errorf("analysis maximum spool bytes must be positive")
	}
	al.spoolDir = dir
	al.maxSpoolBytes = maxSpoolBytes
	return nil
}

func (al *AnalysisLog) ensureSpoolLocked() error {
	if al.spool != nil {
		return nil
	}
	if al.maxSpoolBytes <= 0 {
		al.maxSpoolBytes = DefaultAnalysisMaxSpoolBytes
	}
	spool, err := newAnalysisEventSpool(al.spoolDir, al.maxSpoolBytes)
	if err != nil {
		return err
	}
	al.spool = spool
	return nil
}

func (al *AnalysisLog) appendRawEventLocked(event Event, data []byte) error {
	if err := al.ensureSpoolLocked(); err != nil {
		return err
	}
	if err := al.spool.append(data); err != nil {
		return fmt.Errorf("failed to append %s event: %w", event.GetType(), err)
	}
	al.eventCount++
	al.captureScriptMetadataLocked(event)
	return nil
}

func (al *AnalysisLog) appendExistingEvent(event Event, data []byte) error {
	al.mu.Lock()
	defer al.mu.Unlock()
	if al.sealed {
		return fmt.Errorf("cannot append to sealed analysis log")
	}
	if err := al.appendRawEventLocked(event, data); err != nil {
		al.recordAppendErrorLocked(err)
		return err
	}
	if event.GetSequenceID() > al.sequenceCounter {
		al.sequenceCounter = event.GetSequenceID()
	}
	return nil
}

func (al *AnalysisLog) captureScriptMetadataLocked(event Event) {
	if al.scriptCaptured || event.GetType() != EventTypeActivityComplete {
		return
	}
	activity, ok := event.(*ActivityCompleteEvent)
	if !ok {
		return
	}
	activityType := activity.Details.ActivityType
	if !strings.Contains(activityType, "get-script") &&
		!strings.Contains(activityType, "get-latest-script") &&
		!strings.Contains(activityType, "select_script_version") {
		return
	}
	scriptValue, ok := activity.Details.Result["Script"]
	if !ok {
		return
	}
	script, ok := scriptValue.(map[string]any)
	if !ok {
		return
	}
	al.ScriptID, _ = safeGetString(script, "id")
	al.ScriptName, _ = safeGetString(script, "name")
	al.ScriptBody, _ = safeGetString(script, "contents")
	al.scriptCaptured = true
}

func (al *AnalysisLog) recordAppendErrorLocked(err error) {
	if al.appendErr == nil {
		al.appendErr = err
	}
}

func (al *AnalysisLog) updateChildWorkflowExecution(sequenceID int, workflowID, runID string) {
	al.mu.Lock()
	defer al.mu.Unlock()
	if al.childUpdates == nil {
		al.childUpdates = make(map[int]childWorkflowExecutionInfo)
	}
	al.childUpdates[sequenceID] = childWorkflowExecutionInfo{workflowID: workflowID, runID: runID}
}

func (al *AnalysisLog) forEachRawEvent(fn func(json.RawMessage) error) error {
	al.mu.Lock()
	spool := al.spool
	if spool != nil {
		if err := spool.flush(); err != nil {
			al.mu.Unlock()
			return err
		}
	}
	childUpdates := make(map[int]childWorkflowExecutionInfo, len(al.childUpdates))
	for sequenceID, update := range al.childUpdates {
		childUpdates[sequenceID] = update
	}
	al.mu.Unlock()
	if spool == nil {
		return nil
	}
	return spool.forEachRawEvent(func(data []byte) error {
		// Child-workflow execution IDs arrive after the start event is recorded.
		// Avoid decoding every event to resolve the small, bounded overlay.
		if len(childUpdates) == 0 || !bytes.Contains(data, []byte(`"type":"ChildWorkflowStart"`)) {
			return fn(json.RawMessage(data))
		}
		var header struct {
			SequenceID int       `json:"sequence_id"`
			Type       EventType `json:"type"`
		}
		if err := json.Unmarshal(data, &header); err != nil {
			return fmt.Errorf("failed to decode analysis event header: %w", err)
		}
		if header.Type != EventTypeChildWorkflowStart {
			return fn(json.RawMessage(data))
		}
		update, ok := childUpdates[header.SequenceID]
		if !ok {
			return fn(json.RawMessage(data))
		}
		event, err := UnmarshalEventJSON(data)
		if err != nil {
			return fmt.Errorf("failed to decode child-workflow start event: %w", err)
		}
		startEvent, ok := event.(*ChildWorkflowStartEvent)
		if !ok {
			return fmt.Errorf("sequence %d is not a child-workflow start event", header.SequenceID)
		}
		startEvent.Details.WorkflowID = update.workflowID
		startEvent.Details.RunID = update.runID
		resolved, err := json.Marshal(startEvent)
		if err != nil {
			return fmt.Errorf("failed to encode child-workflow execution info: %w", err)
		}
		return fn(resolved)
	})
}

// EventCount returns the number of events durably appended to the spool.
func (al *AnalysisLog) EventCount() int {
	al.mu.Lock()
	defer al.mu.Unlock()
	return al.eventCount
}

// SerializedBytes returns the NDJSON bytes currently retained by the spool.
func (al *AnalysisLog) SerializedBytes() int64 {
	al.mu.Lock()
	defer al.mu.Unlock()
	if al.spool == nil {
		return 0
	}
	return al.spool.bytesWritten
}

// ForEachEvent scans the spool without retaining events between callbacks.
func (al *AnalysisLog) ForEachEvent(fn func(Event, json.RawMessage) error) error {
	return al.ForEachEventContext(context.Background(), fn)
}

// ForEachEventContext scans the spool and stops promptly after cancellation.
func (al *AnalysisLog) ForEachEventContext(ctx context.Context, fn func(Event, json.RawMessage) error) error {
	return al.forEachRawEvent(func(data json.RawMessage) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		event, err := UnmarshalEventJSON(data)
		if err != nil {
			return fmt.Errorf("failed to decode analysis event: %w", err)
		}
		return fn(event, data)
	})
}

// ReadEvents materializes the spool for callers that explicitly need random access.
func (al *AnalysisLog) ReadEvents() ([]Event, error) {
	events := make([]Event, 0, al.EventCount())
	if err := al.ForEachEvent(func(event Event, _ json.RawMessage) error {
		events = append(events, event)
		return nil
	}); err != nil {
		return nil, err
	}
	return events, nil
}

func (al *AnalysisLog) metadataJSON() ([]byte, error) {
	al.mu.Lock()
	executionInfo := make(map[string]any, len(al.WorkflowExecutionInfo))
	for key, value := range al.WorkflowExecutionInfo {
		executionInfo[key] = value
	}
	metadata := struct {
		ScriptID              string         `json:"script_id,omitempty"`
		ScriptName            string         `json:"script_name,omitempty"`
		ScriptBody            string         `json:"script_body,omitempty"`
		WorkflowName          string         `json:"workflow_name,omitempty"`
		WorkflowStatus        string         `json:"workflow_status,omitempty"`
		WorkflowStartTime     any            `json:"workflow_start_time,omitempty"`
		WorkflowCloseTime     any            `json:"workflow_close_time,omitempty"`
		WorkflowExecutionInfo map[string]any `json:"workflow_execution_info,omitempty"`
	}{
		ScriptID:              al.ScriptID,
		ScriptName:            al.ScriptName,
		ScriptBody:            al.ScriptBody,
		WorkflowName:          al.WorkflowName,
		WorkflowStatus:        al.WorkflowStatus,
		WorkflowExecutionInfo: executionInfo,
	}
	if !al.WorkflowStartTime.IsZero() {
		metadata.WorkflowStartTime = al.WorkflowStartTime
	}
	if !al.WorkflowCloseTime.IsZero() {
		metadata.WorkflowCloseTime = al.WorkflowCloseTime
	}
	al.mu.Unlock()
	data, err := json.Marshal(metadata)
	if err != nil {
		return nil, fmt.Errorf("failed to encode analysis metadata: %w", err)
	}
	return data, nil
}

// WriteJSON streams the existing analysis response shape without materializing its events.
func (al *AnalysisLog) WriteJSON(w io.Writer) error {
	metadata, err := al.metadataJSON()
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, `{"events":[`); err != nil {
		return fmt.Errorf("failed to write analysis response: %w", err)
	}
	first := true
	if err := al.forEachRawEvent(func(data json.RawMessage) error {
		if !first {
			if _, err := io.WriteString(w, ","); err != nil {
				return err
			}
		}
		first = false
		_, err := w.Write(data)
		return err
	}); err != nil {
		return fmt.Errorf("failed to stream analysis events: %w", err)
	}
	if _, err := io.WriteString(w, "]"); err != nil {
		return fmt.Errorf("failed to write analysis response: %w", err)
	}
	if len(metadata) > 2 {
		if _, err := io.WriteString(w, ","); err != nil {
			return fmt.Errorf("failed to write analysis response: %w", err)
		}
		if _, err := w.Write(metadata[1 : len(metadata)-1]); err != nil {
			return fmt.Errorf("failed to write analysis metadata: %w", err)
		}
	}
	if _, err := io.WriteString(w, "}"); err != nil {
		return fmt.Errorf("failed to finish analysis response: %w", err)
	}
	return nil
}

// MarshalJSON preserves compatibility for non-streaming callers.
func (al *AnalysisLog) MarshalJSON() ([]byte, error) {
	var output bytes.Buffer
	if err := al.WriteJSON(&output); err != nil {
		return nil, err
	}
	return output.Bytes(), nil
}

func (al *AnalysisLog) finalize() error {
	al.mu.Lock()
	defer al.mu.Unlock()
	al.sealed = true
	if al.spool == nil {
		return nil
	}
	if err := al.spool.finalize(); err != nil {
		al.recordAppendErrorLocked(err)
		return err
	}
	return nil
}

// Close removes the private spool owned by the analysis result.
func (al *AnalysisLog) Close() error {
	al.mu.Lock()
	defer al.mu.Unlock()
	if al.spool == nil {
		return nil
	}
	err := al.spool.remove()
	if al.spool.path == "" {
		al.spool = nil
	}
	return err
}
