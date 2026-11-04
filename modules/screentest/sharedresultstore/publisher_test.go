// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

type postCall struct {
	endpoint    string
	document    *scriptrt.File
	headers     map[string]string
	auth        string
	contentType string
}

type fakeFilePoster struct {
	calls     []postCall
	bodies    []string
	responses []httpmodule.Response
	err       error
}

func (*fakeFilePoster) HasAuthProfile(name string) bool { return name == "uploader" }

func (p *fakeFilePoster) Post(_ workflow.Context, endpoint, body string, headers map[string]string, auth, contentType string, _ bool) (*httpmodule.Response, error) {
	p.calls = append(p.calls, postCall{endpoint, nil, headers, auth, contentType})
	p.bodies = append(p.bodies, body)
	return p.respond()
}

func (p *fakeFilePoster) PostFile(_ context.Context, endpoint string, document *scriptrt.File, headers map[string]string, auth, contentType string) (*httpmodule.Response, error) {
	p.calls = append(p.calls, postCall{endpoint, document, headers, auth, contentType})
	return p.respond()
}

func (p *fakeFilePoster) respond() (*httpmodule.Response, error) {
	if p.err != nil {
		return nil, p.err
	}
	if len(p.responses) == 0 {
		return nil, fmt.Errorf("unexpected file POST without a configured response")
	}
	response := p.responses[0]
	if len(p.responses) > 1 {
		p.responses = p.responses[1:]
	}
	return &response, nil
}

func validConfig() Config {
	return Config{BaseURL: "https://results.example.com/prefix/?tenant=shared+tenant+%26other%3D1&source=screen%2Ftest", AuthProfile: "uploader"}
}

const receiptContentHash = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func storedRecordResponse() httpmodule.Response {
	return httpmodule.Response{StatusCode: http.StatusCreated, Body: `{"status":"stored","record_id":"arbitrary-record-id","content_hash":"` + receiptContentHash + `"}`}
}

func storedDispatchResponse() httpmodule.Response {
	return httpmodule.Response{StatusCode: http.StatusCreated, Body: `{"status":"stored","message_id":"arbitrary-message-id","content_hash":"` + receiptContentHash + `"}`}
}

func duplicateDispatchResponse() httpmodule.Response {
	return httpmodule.Response{StatusCode: http.StatusOK, Body: `{"status":"duplicate","message_id":"arbitrary-message-id","content_hash":"` + receiptContentHash + `"}`}
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Config)
	}{
		{"plain HTTP", func(c *Config) { c.BaseURL = "http://results.example.com" }},
		{"relative URL", func(c *Config) { c.BaseURL = "/results" }},
		{"credentials", func(c *Config) { c.BaseURL = "https://user:password@results.example.com" }},
		{"missing tenant", func(c *Config) { c.BaseURL = "https://results.example.com" }},
		{"empty query", func(c *Config) { c.BaseURL = "https://results.example.com?" }},
		{"fragment", func(c *Config) { c.BaseURL = "https://results.example.com#records" }},
		{"empty tenant", func(c *Config) { c.BaseURL = "https://results.example.com?tenant=" }},
		{"padded tenant", func(c *Config) { c.BaseURL = "https://results.example.com?tenant=+tenant+" }},
		{"duplicate tenant", func(c *Config) { c.BaseURL = "https://results.example.com?tenant=first&tenant=second" }},
		{"invalid query escape", func(c *Config) { c.BaseURL = "https://results.example.com?tenant=%zz" }},
		{"invalid query separator", func(c *Config) { c.BaseURL = "https://results.example.com?tenant=first;second" }},
		{"empty profile", func(c *Config) { c.AuthProfile = "" }},
		{"padded profile", func(c *Config) { c.AuthProfile = " uploader " }},
	}
	if err := validConfig().Validate(); err != nil {
		t.Fatalf("valid configuration: %v", err)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			config := validConfig()
			test.edit(&config)
			if err := config.Validate(); err == nil {
				t.Fatal("Validate() succeeded for invalid configuration")
			}
		})
	}
}

func TestNewRequiresConfiguredHTTPProfile(t *testing.T) {
	config := validConfig()
	w := workertest.NewRecordingWorker()
	if _, err := New(&config, nil, w); err == nil {
		t.Fatal("New() accepted configured publishing without the HTTP module")
	}
	var absentModule *httpmodule.Module
	if _, err := New(&config, absentModule, w); err == nil {
		t.Fatal("New() accepted a nil HTTP module pointer")
	}
	config.AuthProfile = "missing"
	if _, err := New(&config, &fakeFilePoster{}, w); err == nil {
		t.Fatal("New() accepted an unknown HTTP profile")
	}
	config.BaseURL = "http://results.example.com"
	if _, err := New(&config, &fakeFilePoster{}, w); err == nil {
		t.Fatal("New() accepted invalid configuration")
	}
}

func TestPublishDisabled(t *testing.T) {
	publisher, env := newTestPublisher(t, nil, nil)
	env.SetOnActivityStartedListener(func(*activity.Info, context.Context, converter.EncodedValues) {
		t.Error("disabled publishing scheduled an activity")
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		if err := publisher.PublishDispatch(ctx, nil); err != nil {
			return err
		}
		return publisher.PublishRecord(ctx, nil)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("disabled publishing: %v", err)
	}
}

func TestPublishRoutesAndForwardsFileToHTTP(t *testing.T) {
	for _, test := range []struct {
		name     string
		path     string
		response httpmodule.Response
		publish  func(*Publisher, workflow.Context, *scriptrt.File) error
	}{
		{"dispatch insert", routes.DispatchesPath, storedDispatchResponse(), (*Publisher).PublishDispatch},
		{"dispatch duplicate", routes.DispatchesPath, duplicateDispatchResponse(), (*Publisher).PublishDispatch},
		{"record insert", routes.RecordsPath, storedRecordResponse(), (*Publisher).PublishRecord},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validConfig()
			client := &fakeFilePoster{responses: []httpmodule.Response{test.response}}
			publisher, env := newTestPublisher(t, &config, client)
			config.BaseURL = "https://changed.example.com"
			document := scriptrt.NewFile("document.json", "results", "document.json")
			env.ExecuteWorkflow(func(ctx workflow.Context) error { return test.publish(publisher, ctx, document) })
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("publish: %v", err)
			}
			if len(client.calls) != 1 {
				t.Fatalf("HTTP calls = %d, want 1", len(client.calls))
			}
			call := client.calls[0]
			wantURL := "https://results.example.com/prefix" + test.path + "?tenant=shared+tenant+%26other%3D1&source=screen%2Ftest"
			if call.endpoint != wantURL || call.document == nil || *call.document != *document || call.auth != "uploader" || call.contentType != "application/json" || len(call.headers) != 0 {
				t.Fatalf("PostFile() arguments = %+v, want URL %q, file reference, auth profile, and JSON", call, wantURL)
			}
		})
	}
}

func TestPublishUsesRecordedConfiguration(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			client := &fakeFilePoster{responses: []httpmodule.Response{storedDispatchResponse()}}
			config := validConfig()
			var current *Config
			if !enabled {
				current = &config
			}
			publisher, env := newTestPublisher(t, current, client)
			recorded := workflowConfig{Enabled: enabled, Config: config}
			recorded.Config.BaseURL = "https://recorded.example.com?tenant=recorded-tenant"
			env.OnSideEffect().Return(recorded).Once()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return publisher.PublishDispatch(ctx, scriptrt.NewFile("dispatch.json", "results", "dispatch.json"))
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if !enabled && len(client.calls) != 0 {
				t.Fatal("disabled recorded configuration scheduled an HTTP request")
			}
			wantURL := "https://recorded.example.com" + routes.DispatchesPath + "?tenant=recorded-tenant"
			if enabled && (len(client.calls) != 1 || client.calls[0].endpoint != wantURL) {
				t.Fatalf("HTTP calls = %+v, want recorded URL", client.calls)
			}
			env.AssertExpectations(t)
		})
	}
}

func TestPublishRejectsUnreadableRecordedConfiguration(t *testing.T) {
	config := validConfig()
	client := &fakeFilePoster{}
	publisher, env := newTestPublisher(t, &config, client)
	env.OnSideEffect().Return("invalid configuration snapshot").Once()
	var publishErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		publishErr = publisher.PublishDispatch(ctx, scriptrt.NewFile("dispatch.json", "results", "dispatch.json"))
		return publishErr
	})
	decodeErr := errors.Unwrap(publishErr)
	if decodeErr == nil || !strings.Contains(decodeErr.Error(), "cannot unmarshal string") {
		t.Fatalf("publish error = %v, want wrapped configuration decode error", publishErr)
	}
	if !strings.HasPrefix(publishErr.Error(), "read shared result-store configuration:") {
		t.Fatalf("publish error = %v, want configuration error context", publishErr)
	}
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), publishErr.Error()) {
		t.Fatalf("workflow error = %v, want propagated configuration error", err)
	}
	if len(client.calls) != 0 {
		t.Fatalf("HTTP calls = %d, want none after configuration decode failure", len(client.calls))
	}
	env.AssertExpectations(t)
}

func TestPublishRecordedEnabledConfigWithoutHTTPModule(t *testing.T) {
	var absentModule *httpmodule.Module
	publisher, env := newTestPublisher(t, nil, absentModule)
	if publisher.client != nil {
		t.Fatal("absent HTTP module was retained as a typed-nil interface")
	}
	env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: validConfig()}).Once()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return publisher.PublishDispatch(ctx, scriptrt.NewFile("dispatch.json", "results", "dispatch.json"))
	})
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "requires the HTTP module") {
		t.Fatalf("publish with missing HTTP dependency = %v, want explicit missing-module error", err)
	}
	env.AssertExpectations(t)
}

func TestPublishRejectsMissingDocument(t *testing.T) {
	client := &fakeFilePoster{}
	env := publishTest(t, client, nil)
	assertNonRetryable(t, env.GetWorkflowError())
	if len(client.calls) != 0 {
		t.Fatal("missing document reached HTTP module")
	}
}

func TestPublishRejectsPermanentStatusWithoutResponseBody(t *testing.T) {
	for _, status := range []int{301, 400, 401, 403, 404, 409, 413, 415, 422} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			client := &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: status, Body: "private response detail"}}}
			env := publishTest(t, client, scriptrt.NewFile("record.json", "results", "record.json"))
			err := env.GetWorkflowError()
			assertNonRetryable(t, err)
			if strings.Contains(err.Error(), "private response detail") || len(client.calls) != 1 {
				t.Fatalf("permanent response error = %v; calls = %d", err, len(client.calls))
			}
		})
	}
}

func TestPublishPropagatesHTTPErrorAndCancellation(t *testing.T) {
	for _, cause := range []error{errors.New("transport unavailable"), temporal.NewCanceledError("request canceled")} {
		t.Run(cause.Error(), func(t *testing.T) {
			client := &fakeFilePoster{err: cause}
			env := publishTest(t, client, scriptrt.NewFile("record.json", "results", "record.json"))
			err := env.GetWorkflowError()
			wantAttempts := 3
			if temporal.IsCanceledError(cause) {
				wantAttempts = 1
			}
			if err == nil || !strings.Contains(err.Error(), cause.Error()) || len(client.calls) != wantAttempts {
				t.Fatalf("publish error = %v; calls = %d, want propagated HTTP error", err, len(client.calls))
			}
			if temporal.IsCanceledError(cause) && !temporal.IsCanceledError(err) {
				t.Fatalf("cancellation became an ordinary error: %v", err)
			}
		})
	}
}

func TestPublishUsesDedicatedActivityWithOnlyFileReference(t *testing.T) {
	config := validConfig()
	client := &fakeFilePoster{responses: []httpmodule.Response{storedDispatchResponse()}}
	publisher, env := newTestPublisher(t, &config, client)
	document := scriptrt.NewFile("dispatch.json", "results", "dispatch.json")
	started := 0
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, args converter.EncodedValues) {
		started++
		var payload publishActivityArgs
		if decodeErr := args.Get(&payload); decodeErr != nil {
			t.Error(decodeErr)
		}
		if info.ActivityType.Name != "screentest/publish_shared_result_store" || payload.URL != "https://results.example.com/prefix"+routes.DispatchesPath+"?tenant=shared+tenant+%26other%3D1&source=screen%2Ftest" || payload.Path != routes.DispatchesPath || payload.AuthProfile != "uploader" || payload.Document == nil || *payload.Document != *document {
			t.Errorf("activity %s payload = %+v, want dedicated file-reference request", info.ActivityType.Name, payload)
		}
		encoded, encodeErr := json.Marshal(payload)
		if encodeErr != nil || strings.Contains(string(encoded), `"body"`) || strings.Contains(string(encoded), `"access_token"`) || strings.Contains(string(encoded), `"client_secret"`) {
			t.Errorf("activity payload = %s, error=%v, want no document bytes or credentials", encoded, encodeErr)
		}
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return publisher.PublishDispatch(ctx, document)
	})
	if err := env.GetWorkflowError(); err != nil || started != 1 || len(client.calls) != 1 {
		t.Fatalf("publish result = %v; activities=%d; POSTs=%d, want one dedicated activity and one POST", err, started, len(client.calls))
	}
	env.AssertExpectations(t)
}

func publishTest(t *testing.T, client *fakeFilePoster, document *scriptrt.File) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	config := validConfig()
	publisher, env := newTestPublisher(t, &config, client)
	env.ExecuteWorkflow(func(ctx workflow.Context) error { return publisher.PublishRecord(ctx, document) })
	return env
}

func newTestPublisher(t *testing.T, config *Config, client filePoster) (*Publisher, *testsuite.TestWorkflowEnvironment) {
	t.Helper()
	w := workertest.NewRecordingWorker()
	publisher, err := New(config, client, w)
	if err != nil {
		t.Fatal(err)
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	registerTestActivities(env, w)
	return publisher, env
}

func registerTestActivities(env *testsuite.TestWorkflowEnvironment, w *workertest.RecordingWorker) {
	for name, fn := range w.Activities {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
}

func assertNonRetryable(t *testing.T, err error) {
	t.Helper()
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if applicationErr, ok := cause.(*temporal.ApplicationError); ok && applicationErr.NonRetryable() {
			return
		}
	}
	t.Fatalf("error = %v, want non-retryable application error in the error chain", err)
}
