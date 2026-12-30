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

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestHTTPStarlarkBodyEncoding(t *testing.T) {
	for _, tc := range []struct {
		name, verb, argument, text, parts string
	}{
		{name: "get", verb: "get"},
		{name: "literal", verb: "post", argument: `, body = "raw"`, text: `"raw"`},
		{name: "omitted", verb: "post_result"},
		{name: "empty", verb: "put", argument: `, body = ""`},
		{name: "patch literal", verb: "patch", argument: `, body = "raw"`, text: `"raw"`},
		{name: "single part", verb: "patch", argument: `, body = [http.part("part", text="{}")]`, parts: `[{"field":"part","content_type":"text/plain","body":"{}"}]`},
		{name: "tuple repeated names", verb: "post", argument: `, body = (http.part("part", text="{secret:PART_LITERAL}"), http.part("part", text=""))`, parts: `[{"field":"part","content_type":"text/plain","body":"{secret:PART_LITERAL}"},{"field":"part","content_type":"text/plain","body":""}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests, activities atomic.Int32
			server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				requests.Add(1)
				if tc.parts != "" {
					reader, err := r.MultipartReader()
					if err != nil {
						t.Error(err)
						return
					}
					var expected []struct {
						Field, Body string
						ContentType string `json:"content_type"`
					}
					if err := json.Unmarshal([]byte(tc.parts), &expected); err != nil {
						t.Error(err)
						return
					}
					for _, want := range expected {
						part, err := reader.NextPart()
						if err != nil {
							t.Error(err)
							return
						}
						data, err := io.ReadAll(part)
						if err != nil || string(data) != want.Body || part.FormName() != want.Field || part.Header.Get("Content-Type") != want.ContentType {
							t.Errorf("multipart part = %s, %v, want %+v", data, err, want)
						}
					}
					if _, err := reader.NextPart(); err != io.EOF {
						t.Errorf("extra multipart data: %v", err)
					}
				} else {
					data, err := io.ReadAll(r.Body)
					want := ""
					if tc.text != "" {
						want = "raw"
					}
					wantContentType := "application/json"
					if tc.verb == "get" {
						wantContentType = ""
					}
					if err != nil || string(data) != want || r.Header.Get("Content-Type") != wantContentType {
						t.Errorf("raw body/type = %q/%q, error=%v", data, r.Header.Get("Content-Type"), err)
					}
				}
				w.WriteHeader(201)
			}))
			defer server.Close()
			call := fmt.Sprintf("http.%s(%q%s, retry = False)", tc.verb, server.URL, tc.argument)
			script := "def run():\n    return " + call
			if tc.verb == "post_result" {
				script = "def run():\n    response, error = " + call + "\n    if error:\n        fail(error)\n    return response"
			}
			response, err := executeMultipartScript(t, script, nil, 0, nil, func(env *testsuite.TestWorkflowEnvironment) {
				env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, values converter.EncodedValues) {
					activities.Add(1)
					var args struct{ Body, Multipart json.RawMessage }
					if err := values.Get(&args); err != nil {
						t.Error(err)
					}
					wantHeartbeat := requestHeartbeatTimeout
					if tc.verb == "get" {
						wantHeartbeat = 0
					}
					if info.HeartbeatTimeout != wantHeartbeat {
						t.Errorf("heartbeat timeout = %v, want %v", info.HeartbeatTimeout, wantHeartbeat)
					}
					if string(args.Body) != tc.text || string(args.Multipart) != tc.parts || info.ActivityType.Name != "http/"+strings.TrimSuffix(tc.verb, "_result") {
						t.Errorf("recorded body/type = %s/%s/%s", args.Body, args.Multipart, info.ActivityType.Name)
					}
				})
			})
			if err != nil || response == nil || response.StatusCode != 201 || requests.Load() != 1 || activities.Load() != 1 {
				t.Fatalf("response=%+v error=%v requests=%d activities=%d", response, err, requests.Load(), activities.Load())
			}
		})
	}
}

func TestHTTPRecordedHeartbeatDeadline(t *testing.T) {
	heartbeat := make(chan struct{}, 1)
	server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-heartbeat:
			w.WriteHeader(201)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	m, err := NewModule(&ModuleConfig{Timeout: "5s"}, workertest.NewRecordingWorker())
	if err != nil {
		t.Fatal(err)
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetTestTimeout(10 * time.Second)
	env.RegisterActivityWithOptions(m.sa.Post, activity.RegisterOptions{Name: "http/post"})
	env.SetOnActivityHeartbeatListener(func(_ *activity.Info, _ converter.EncodedValues) {
		heartbeat <- struct{}{}
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		// A scheduled activity keeps its recorded timeout when workers change.
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 30 * time.Second,
			HeartbeatTimeout:    10 * time.Second,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
		})
		var response Response
		if err := workflow.ExecuteActivity(ctx, "http/post", requestActivityArgs{URL: server.URL, Body: "raw"}).Get(ctx, &response); err != nil {
			return err
		}
		if response.StatusCode != 201 {
			return fmt.Errorf("heartbeat-gated response status = %d", response.StatusCode)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPRawRequestHeartbeats(t *testing.T) {
	heartbeat := make(chan struct{}, 1)
	server := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-heartbeat:
			w.WriteHeader(201)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	script := fmt.Sprintf("def run():\n    return http.post(%q, body=\"raw\", retry=False)", server.URL)
	response, err := executeMultipartScript(t, script, nil, 0, &ModuleConfig{Timeout: "15s"}, func(env *testsuite.TestWorkflowEnvironment) {
		env.SetOnActivityHeartbeatListener(func(_ *activity.Info, _ converter.EncodedValues) {
			select {
			case heartbeat <- struct{}{}:
			default:
			}
		})
	})
	if err != nil || response == nil || response.StatusCode != 201 {
		t.Fatalf("heartbeat-gated response=%+v error=%v", response, err)
	}
}
