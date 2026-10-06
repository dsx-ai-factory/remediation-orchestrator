// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package filetransfer

import (
	"errors"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
)

type recordedMetric struct {
	name string
	tags map[string]string
}

type recordingMetricsState struct {
	mu       sync.Mutex
	counters []recordedMetric
	timers   []recordedMetric
}

type recordingMetricsHandler struct {
	state *recordingMetricsState
	tags  map[string]string
}

func (h recordingMetricsHandler) WithTags(tags map[string]string) client.MetricsHandler {
	merged := make(map[string]string, len(h.tags)+len(tags))
	for name, value := range h.tags {
		merged[name] = value
	}
	for name, value := range tags {
		merged[name] = value
	}
	return recordingMetricsHandler{state: h.state, tags: merged}
}

func (h recordingMetricsHandler) Counter(name string) client.MetricsCounter {
	return recordingMetricsCounter(func(int64) {
		h.state.mu.Lock()
		defer h.state.mu.Unlock()
		h.state.counters = append(h.state.counters, recordedMetric{name: name, tags: cloneMetricTags(h.tags)})
	})
}

func (recordingMetricsHandler) Gauge(string) client.MetricsGauge {
	return recordingMetricsGauge(func(float64) {})
}

func (h recordingMetricsHandler) Timer(name string) client.MetricsTimer {
	return recordingMetricsTimer(func(time.Duration) {
		h.state.mu.Lock()
		defer h.state.mu.Unlock()
		h.state.timers = append(h.state.timers, recordedMetric{name: name, tags: cloneMetricTags(h.tags)})
	})
}

type recordingMetricsCounter func(int64)

func (counter recordingMetricsCounter) Inc(value int64) {
	counter(value)
}

type recordingMetricsGauge func(float64)

func (gauge recordingMetricsGauge) Update(value float64) {
	gauge(value)
}

type recordingMetricsTimer func(time.Duration)

func (timer recordingMetricsTimer) Record(value time.Duration) {
	timer(value)
}

func cloneMetricTags(tags map[string]string) map[string]string {
	cloned := make(map[string]string, len(tags))
	for name, value := range tags {
		cloned[name] = value
	}
	return cloned
}

func TestUploadDirectoryEmitsOneBoundedTerminalMetric(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		module       *Module
		args         UploadDirectoryArgs
		wantResult   string
		wantCategory string
	}{
		{
			name: "validation failure",
			module: &Module{
				command:     &recordingCommandExecutor{},
				objectstore: &fakeWritePresignedPostCreator{},
			},
			args:         UploadDirectoryArgs{Directory: "/logs", Prefix: "uploads"},
			wantResult:   "failure",
			wantCategory: "validation_error",
		},
		{
			name: "presign failure",
			module: &Module{
				command:     &recordingCommandExecutor{},
				objectstore: &fakeWritePresignedPostCreator{err: errors.New("signing failed")},
			},
			args:         UploadDirectoryArgs{NodeID: "node-1", Directory: "/logs", Prefix: "uploads"},
			wantResult:   "failure",
			wantCategory: "presign_error",
		},
		{
			name: "upload failure",
			module: &Module{
				command: &recordingCommandExecutor{results: []*command.ExecuteCommandResult{{ExitCode: 1}}},
				objectstore: &fakeWritePresignedPostCreator{post: &objectstore.PresignedPost{
					URL: "https://uploads.example.test", Fields: map[string]string{"key": "uploads/"},
				}},
			},
			args:         UploadDirectoryArgs{NodeID: "node-1", Directory: "/logs", Prefix: "uploads"},
			wantResult:   "failure",
			wantCategory: "upload_error",
		},
		{
			name: "success",
			module: &Module{
				command: &recordingCommandExecutor{results: []*command.ExecuteCommandResult{{ExitCode: 0}}},
				objectstore: &fakeWritePresignedPostCreator{post: &objectstore.PresignedPost{
					URL: "https://uploads.example.test", Fields: map[string]string{"key": "uploads/"},
				}},
			},
			args:         UploadDirectoryArgs{NodeID: "node-1", Directory: "/logs", Prefix: "uploads"},
			wantResult:   "success",
			wantCategory: "success",
		},
		{
			name: "best effort cleanup failure",
			module: &Module{
				command: &recordingCommandExecutor{results: []*command.ExecuteCommandResult{{ExitCode: 0}, {ExitCode: 1}}},
				objectstore: &fakeWritePresignedPostCreator{post: &objectstore.PresignedPost{
					URL: "https://uploads.example.test", Fields: map[string]string{"key": "uploads/"},
				}},
			},
			args: UploadDirectoryArgs{
				NodeID: "node-1", Directory: "/var/log/diagnostics", Prefix: "uploads", ClearAfterSuccess: true,
			},
			wantResult:   "success",
			wantCategory: "cleanup_error",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			state := &recordingMetricsState{}
			handler := recordingMetricsHandler{state: state}
			testSuite := &testsuite.WorkflowTestSuite{}
			testSuite.SetMetricsHandler(handler)
			env := testSuite.NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return test.module.UploadDirectory(ctx, test.args)
			})

			state.mu.Lock()
			defer state.mu.Unlock()
			assertTerminalMetric(t, state.counters, uploadDirectoryTotalMetric, test.wantResult, test.wantCategory)
			assertTerminalMetric(t, state.timers, uploadDirectoryDurationMetric, test.wantResult, test.wantCategory)
		})
	}
}

func assertTerminalMetric(t *testing.T, metrics []recordedMetric, name, wantResult, wantCategory string) {
	t.Helper()

	var matches []recordedMetric
	for _, metric := range metrics {
		if metric.name == name {
			matches = append(matches, metric)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("%s samples = %d, want 1", name, len(matches))
	}
	if matches[0].tags["result"] != wantResult || matches[0].tags["category"] != wantCategory {
		t.Errorf("%s tags = %v, want result=%q category=%q", name, matches[0].tags, wantResult, wantCategory)
	}
	if len(matches[0].tags) != 2 {
		t.Errorf("%s tags = %v, want only result and category", name, matches[0].tags)
	}
}
