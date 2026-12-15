// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package http

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/activity"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// Frozen from the legacy upload/file producers and activity JSON tags.
// Do not generate this input with the current request or part types: replay
// matches the activity command, not its input payload.
const legacyUploadJSON = `{"method":"","url":"https://example.invalid/upload","headers":{},"multipart":[{"field":"attachment","file_name":"","file":{"name":"report.txt","file_source":"http","file_source_internal_id":"{\"url\":\"https://example.invalid/log.txt\"}"}}]}`

const legacyUploadScript = `def run():
    file = http.file("https://example.invalid/log.txt", name="report.txt")
    return http.upload("https://example.invalid/upload", file, field="attachment")`

func TestUploadExecutesFrozenLegacyInput(t *testing.T) {
	var opened, closed atomic.Int32
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("http", postFileSource{open: func(ctx context.Context) (io.ReadCloser, error) {
		if !activity.IsActivity(ctx) {
			t.Error("legacy File opened outside its activity")
		}
		opened.Add(1)
		return &multipartTrackedReader{Reader: strings.NewReader("legacy bytes"), closed: &closed}, nil
	}})
	client := &stdhttp.Client{Transport: postFileTransport(func(req *stdhttp.Request) (*stdhttp.Response, error) {
		if req.Method != "POST" || req.GetBody == nil || closed.Load() != 1 {
			return nil, fmt.Errorf("legacy upload lost its buffered request body")
		}
		reader, err := req.MultipartReader()
		if err != nil {
			return nil, err
		}
		part, err := reader.NextPart()
		if err != nil {
			return nil, err
		}
		if part.FormName() != "attachment" || part.FileName() != "report.txt" || part.Header.Get("Content-Type") != "application/octet-stream" {
			t.Errorf("legacy part headers changed: %v", part.Header)
		}
		data, err := io.ReadAll(part)
		if err != nil || string(data) != "legacy bytes" {
			t.Errorf("content=%q error=%v", data, err)
		}
		return &stdhttp.Response{StatusCode: 201, Header: stdhttp.Header{}, Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
	})}
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
	a := &activities{client: client, timeout: time.Second}
	env.RegisterActivityWithOptions(a.Upload, activity.RegisterOptions{Name: "http/upload"})
	if _, err := env.ExecuteActivity("http/upload", json.RawMessage(legacyUploadJSON)); err != nil {
		t.Fatal(err)
	}
	if opened.Load() != 1 || closed.Load() != 1 {
		t.Errorf("opens=%d closes=%d", opened.Load(), closed.Load())
	}
}

func TestUploadStarlarkReplaysLegacyHistory(t *testing.T) {
	const workflowName = "http-legacy-starlark-upload"
	m := &Module{uploadFn: temporalutil.NewExecuteActivityFunc[requestActivityArgs, Response]("http", "upload", nil, temporalutil.Timeout{
		StartToClose: 150 * time.Second, ScheduleToClose: 4 * time.Minute,
	})}
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("http", m)))
	replayer := temporalworker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		session, err := rt.LoadScript(&scriptrt.Script{Name: "legacy_upload.star", Contents: legacyUploadScript}, scriptrt.WithWorkflowContext(ctx))
		if err != nil {
			return err
		}
		fn, err := session.GetGlobal("run")
		if err != nil {
			return err
		}
		_, err = session.Execute(fn, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
		return err
	}, workflow.RegisterOptions{Name: workflowName})
	history := httpLegacyRetryHistory(t, workflowName, "http-replay")
	scheduled := history.Events[4].GetActivityTaskScheduledEventAttributes()
	scheduled.ActivityType.Name = "http/upload"
	scheduled.Input = &commonpb.Payloads{Payloads: []*commonpb.Payload{{Metadata: map[string][]byte{"encoding": []byte("json/plain")}, Data: []byte(legacyUploadJSON)}}}
	if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), history); err != nil {
		t.Fatalf("legacy public Upload replay: %v", err)
	}
}

func TestUploadPreservesSizeToleranceAndRedirects(t *testing.T) {
	for _, tc := range []struct {
		name     string
		size     int64
		data     string
		redirect int
	}{
		{name: "zero empty size"},
		{name: "stale positive size", size: 99, data: "data"},
		{name: "308 known size", size: 4, data: "data", redirect: 308},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests, opened, closed atomic.Int32
			server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				requests.Add(1)
				file, _, err := r.FormFile("attachment")
				if err != nil {
					t.Error(err)
					return
				}
				data, err := io.ReadAll(file)
				file.Close()
				if err != nil || string(data) != tc.data || r.Method != "POST" || r.ContentLength <= int64(len(data)) {
					t.Errorf("method=%s data=%q length=%d error=%v", r.Method, data, r.ContentLength, err)
				}
				if tc.redirect != 0 && r.URL.Path == "/upload" {
					w.Header().Set("Location", "/done")
					w.WriteHeader(tc.redirect)
					return
				}
				w.WriteHeader(201)
			}))
			defer server.Close()
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("fixture", postFileSource{open: func(context.Context) (io.ReadCloser, error) {
				opened.Add(1)
				return &multipartTrackedReader{Reader: strings.NewReader(tc.data), closed: &closed}, nil
			}})
			ctx := scriptrt.WithFileSourceRegistry(t.Context(), registry)
			file := scriptrt.NewFileWithSize("report.txt", "fixture", "reference", tc.size)
			a := &activities{client: server.Client(), timeout: time.Second}
			response, err := a.Upload(ctx, requestActivityArgs{URL: server.URL + "/upload", Multipart: []multipartPart{{Name: "attachment", File: file}}})
			wantRequests := int32(1)
			if tc.redirect != 0 {
				wantRequests = 2
			}
			if err != nil || response.StatusCode != 201 || requests.Load() != wantRequests || opened.Load() != 1 || closed.Load() != 1 {
				t.Fatalf("response=%+v err=%v requests=%d opens=%d closes=%d", response, err, requests.Load(), opened.Load(), closed.Load())
			}
		})
	}
}
