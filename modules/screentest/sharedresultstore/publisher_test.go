// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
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
	calls                  []postCall
	bodies                 []string
	responses              []httpmodule.Response
	err                    error
	hasAuthProfile         func(string) bool
	profileChecks          []string
	validateAuthProfileURL func(string, string) error
	urlChecks              [][2]string
	readFileBodies         bool
}

func (p *fakeFilePoster) HasAuthProfile(name string) bool {
	p.profileChecks = append(p.profileChecks, name)
	if p.hasAuthProfile != nil {
		return p.hasAuthProfile(name)
	}
	return name == "uploader"
}

func (p *fakeFilePoster) Post(_ workflow.Context, endpoint, body string, headers map[string]string, auth, contentType string, _ bool) (*httpmodule.Response, error) {
	p.calls = append(p.calls, postCall{endpoint, nil, headers, auth, contentType})
	p.bodies = append(p.bodies, body)
	return p.respond()
}

func (p *fakeFilePoster) ValidateAuthProfileURL(name, endpoint string) error {
	p.urlChecks = append(p.urlChecks, [2]string{name, endpoint})
	if p.validateAuthProfileURL != nil {
		return p.validateAuthProfileURL(name, endpoint)
	}
	return nil
}

func (p *fakeFilePoster) PostFile(ctx context.Context, endpoint string, document *scriptrt.File, headers map[string]string, auth, contentType string) (*httpmodule.Response, error) {
	p.calls = append(p.calls, postCall{endpoint, document, headers, auth, contentType})
	if p.readFileBodies {
		reader, err := document.Open(ctx)
		if err != nil {
			return nil, err
		}
		body, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if readErr != nil {
			return nil, readErr
		}
		if closeErr != nil {
			return nil, closeErr
		}
		p.bodies = append(p.bodies, string(body))
	}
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
	return Config{BaseURL: "https://results.example.com/prefix/?tenant=shared+tenant+%26other%3D1&source=screen%2Ftest", AuthProfile: "uploader", Format: "envelope"}
}

func resolveTestConfig(t *testing.T, config Config) ResolvedConfig {
	t.Helper()
	resolved, err := config.Resolve()
	if err != nil {
		t.Fatalf("resolve publisher configuration: %v", err)
	}
	return resolved
}

const receiptContentHash = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func acceptedResponse() httpmodule.Response {
	return httpmodule.Response{StatusCode: http.StatusCreated, Body: `{"status":"Created"}`}
}

func TestConfigValidate(t *testing.T) {
	for _, test := range []struct {
		name, url, profile, format string
		wantErr                    bool
	}{
		{name: "complete posting URL", url: "https://ingest.example.com/dataflow/dataset/posting"},
		{name: "explicit envelope", url: "https://ingest.example.com/posting", format: "envelope"},
		{name: "raw JSON", url: "https://ingest.example.com/posting", format: "raw"},
		{name: "unknown format", url: "https://ingest.example.com/posting", format: "unknown", wantErr: true},
		{name: "padded format", url: "https://ingest.example.com/posting", format: " raw ", wantErr: true},
		{name: "optional profile", url: "https://ingest.example.com/posting", profile: "uploader"},
		{name: "opaque query", url: "https://ingest.example.com/posting?source=test"},
		{name: "plain HTTP", url: "http://ingest.example.com/posting", wantErr: true},
		{name: "relative URL", url: "/posting", wantErr: true},
		{name: "missing URL", wantErr: true},
		{name: "credentials", url: "https://user:password@ingest.example.com/posting", wantErr: true},
		{name: "fragment", url: "https://ingest.example.com/posting#fragment", wantErr: true},
		{name: "invalid query escape", url: "https://ingest.example.com/posting?key=%zz", wantErr: true},
		{name: "padded profile", url: "https://ingest.example.com/posting", profile: " uploader ", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := (Config{BaseURL: test.url, AuthProfile: test.profile, Format: test.format}).Validate()
			if (err != nil) != test.wantErr {
				t.Fatalf("Validate()=%v, wantErr=%t", err, test.wantErr)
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
	client, err := httpmodule.NewModule(&httpmodule.ModuleConfig{Auth: map[string]httpmodule.OAuthClientCredentials{
		"uploader": {TokenURL: "https://tokens.example.com/token", ClientID: "synthetic-client", ClientSecret: "synthetic-secret"},
	}}, workertest.NewRecordingWorker())
	if err != nil {
		t.Fatal(err)
	}
	config.AuthProfile = "missing"
	if _, err := New(&config, client, w); err == nil {
		t.Fatal("New() accepted an unknown HTTP profile")
	}
	config.AuthProfile = "uploader"
	config.BaseURL = "http://results.example.com"
	if _, err := New(&config, client, w); err == nil {
		t.Fatal("New() accepted invalid configuration")
	}
}

func TestPublishUsesHTTPAuthDestinationPolicy(t *testing.T) {
	for _, test := range []struct {
		name          string
		path          string
		kind, idField string
		restricted    bool
		blocked       bool
	}{
		{name: "unrestricted dispatch", path: routes.DispatchesPath, kind: "dispatch", idField: "message_id"},
		{name: "allowed destination", path: routes.RecordsPath, kind: "result", idField: "record_id", restricted: true},
		{name: "blocked destination", path: routes.RecordsPath, kind: "result", idField: "record_id", restricted: true, blocked: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const documentBody = `{"schema_version":"3.0.0","correlation_id":"run-1","record_id":"record-1","message_id":"dispatch-1","synthetic_document":"auth-policy"}`
			var tokens, posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/token" {
					tokens.Add(1)
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"access_token":"synthetic-token","token_type":"Bearer","expires_in":3600}`)
					return
				}
				posts.Add(1)
				body, err := io.ReadAll(r.Body)
				var envelope publicationEnvelope
				if decodeErr := json.Unmarshal(body, &envelope); decodeErr != nil {
					t.Error(decodeErr)
				}
				received := envelope.Payload
				if err != nil || received != documentBody || r.Method != http.MethodPost || r.URL.Path != test.path || r.URL.Query().Get("tenant") != "test-results" || r.Header.Get("Authorization") != "Bearer synthetic-token" || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("POST body=%q, error=%v, method=%s, path=%s, tenant=%q, auth=%q, content type=%q", body, err, r.Method, r.URL.Path, r.URL.Query().Get("tenant"), r.Header.Get("Authorization"), r.Header.Get("Content-Type"))
				}
				response := acceptedResponse()
				w.WriteHeader(response.StatusCode)
				fmt.Fprint(w, response.Body)
			}))
			t.Cleanup(server.Close)
			var prefixes []string
			if test.restricted {
				prefixes = []string{server.URL + "/"}
				if test.blocked {
					prefixes = []string{"https://other.example.com"}
				}
			}
			client, err := httpmodule.NewModule(&httpmodule.ModuleConfig{Auth: map[string]httpmodule.OAuthClientCredentials{
				"uploader": {
					TokenURL: server.URL + "/token", ClientID: "synthetic-client", ClientSecret: "synthetic-secret",
					AllowedURLPrefixes: prefixes,
				},
			}}, workertest.NewRecordingWorker())
			if err != nil {
				t.Fatal(err)
			}
			config := validConfig()
			publisher, env := newTestPublisher(t, &config, client)
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("results", &observedFileSource{body: documentBody})
			env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
			// A recorded local URL exercises the real HTTP client while constructor
			// validation retains the production HTTPS requirement.
			recorded := resolveTestConfig(t, config)
			recorded.BaseURL = server.URL + test.path + "?tenant=test-results"
			env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: recorded}).Once()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return publisher.publish(ctx, test.kind, test.idField, scriptrt.NewFile("document.json", "results", "document.json"))
			})
			publishErr := env.GetWorkflowError()
			if test.blocked {
				if publishErr == nil || !strings.Contains(publishErr.Error(), "auth profile URL not permitted") || tokens.Load() != 0 || posts.Load() != 0 {
					t.Fatalf("blocked publication error=%v, tokens=%d, POSTs=%d; want rejection before credentials or delivery", publishErr, tokens.Load(), posts.Load())
				}
			} else if publishErr != nil || tokens.Load() != 1 || posts.Load() != 1 {
				t.Fatalf("publication error=%v, tokens=%d, POSTs=%d; want one authenticated publication", publishErr, tokens.Load(), posts.Load())
			}
			env.AssertExpectations(t)
		})
	}
}

func TestConfigForExecutionChecksCurrentHTTPProfileOnlyInActivity(t *testing.T) {
	for _, test := range []struct {
		name           string
		removedProfile bool
		currentEnabled bool
	}{
		{name: "present profile while enabled", currentEnabled: true},
		{name: "present profile while disabled"},
		{name: "removed profile while disabled", removedProfile: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse()}}
			config := validConfig()
			var current *Config
			if test.currentEnabled {
				current = &config
			}
			publisher, env := newTestPublisher(t, current, client)
			client.profileChecks = nil
			client.hasAuthProfile = func(name string) bool { return name == "uploader" && !test.removedProfile }
			recorded := resolveTestConfig(t, config)
			recorded.BaseURL = "https://recorded.example.com?tenant=recorded"
			env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: recorded}).Once()
			started := 0
			wantURL := recorded.BaseURL
			env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, args converter.EncodedValues) {
				started++
				var payload publishActivityArgs
				if decodeErr := args.Get(&payload); decodeErr != nil {
					t.Error(decodeErr)
				}
				if info.ActivityType.Name != "screentest/publish_shared_result_store" || payload.URL != wantURL || payload.AuthProfile != "uploader" {
					t.Errorf("activity %s payload = %+v, want the recorded destination and profile", info.ActivityType.Name, payload)
				}
			})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				publication, selectionErr := publisher.ConfigForExecution(ctx)
				if selectionErr != nil || publication == nil {
					return fmt.Errorf("select recorded configuration: configuration present=%t, error=%v", publication != nil, selectionErr)
				}
				if len(client.profileChecks) != 0 {
					t.Error("selecting the recorded configuration read the current HTTP profile")
				}
				return publisher.PublishVerifiedRecordTo(ctx, *publication, scriptrt.NewFile("record.json", "results", "record.json"), DocumentIdentity{ID: "arbitrary-record-id", ContentHash: receiptContentHash})
			})
			publishErr := env.GetWorkflowError()
			if test.removedProfile {
				assertNonRetryable(t, publishErr)
				if !strings.Contains(publishErr.Error(), "auth_profile") || len(client.calls) != 0 {
					t.Fatalf("publication error=%v, POSTs=%d; want the activity to reject the removed profile", publishErr, len(client.calls))
				}
			} else if publishErr != nil || len(client.calls) != 1 || client.calls[0].endpoint != wantURL {
				t.Fatalf("publication error=%v, POSTs=%+v; want publication to the recorded destination", publishErr, client.calls)
			}
			if started != 1 || len(client.profileChecks) != 1 || client.profileChecks[0] != "uploader" {
				t.Fatalf("activities=%d, HTTP profile checks=%v; want one check inside the activity", started, client.profileChecks)
			}
			env.AssertExpectations(t)
		})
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
		name, path string
		response   httpmodule.Response
		publish    func(*Publisher, workflow.Context, *scriptrt.File) error
		wantErr    bool
	}{
		{"dispatch", routes.DispatchesPath, acceptedResponse(), (*Publisher).PublishDispatch, false},
		{"record", routes.RecordsPath, acceptedResponse(), (*Publisher).PublishRecord, false},
		{"login page", routes.RecordsPath, httpmodule.Response{StatusCode: 200, Body: "login"}, (*Publisher).PublishRecord, true},
		{"unconfirmed creation", routes.RecordsPath, httpmodule.Response{StatusCode: 201}, (*Publisher).PublishRecord, true},
		{"missing receipt", routes.RecordsPath, httpmodule.Response{StatusCode: 204}, (*Publisher).PublishRecord, true},
		{"forbidden", routes.RecordsPath, httpmodule.Response{StatusCode: 403}, (*Publisher).PublishRecord, true},
		{"retries exhausted", routes.RecordsPath, httpmodule.Response{StatusCode: 503}, (*Publisher).PublishRecord, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validConfig()
			config.BaseURL = "https://ingest.example.com/dataflow/dataset/posting?source=screen%2Ftest"
			wantURL := config.BaseURL
			client := &fakeFilePoster{responses: []httpmodule.Response{test.response}, readFileBodies: true}
			publisher, env := newTestPublisher(t, &config, client)
			client.profileChecks = nil
			config.BaseURL = "https://changed.example.com/posting"
			body := `{"schema_version":"3.0.0","correlation_id":"run-1","record_id":"record-1","message_id":"dispatch-1","original":"unchanged"}`
			source := &observedFileSource{body: body}
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("results", source)
			env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return test.publish(publisher, ctx, scriptrt.NewFile("document.json", "results", "document.json"))
			})
			if err := env.GetWorkflowError(); (err != nil) != test.wantErr {
				t.Fatalf("publish=%v wantErr=%t", err, test.wantErr)
			}
			wantCalls := 1
			if test.response.StatusCode == 503 {
				wantCalls = 3
			}
			if len(client.calls) != wantCalls || len(client.bodies) != wantCalls || source.opens.Load() != int32(wantCalls) || source.closes.Load() != int32(wantCalls) {
				t.Fatalf("calls=%d bodies=%d opens=%d closes=%d want %d", len(client.calls), len(client.bodies), source.opens.Load(), source.closes.Load(), wantCalls)
			}
			for i, call := range client.calls {
				if call.endpoint != wantURL || call.auth != "uploader" || call.contentType != "application/json" || len(call.headers) != 0 {
					t.Fatalf("POST changed destination or authentication: %+v", call)
				}
				var envelope publicationEnvelope
				if err := json.Unmarshal([]byte(client.bodies[i]), &envelope); err != nil || envelope.Payload != body || envelope.PublishedAt < 1_000_000_000_000 {
					t.Fatalf("invalid envelope %s: %v", client.bodies[i], err)
				}
			}
		})
	}
}

func TestPublishExportWithoutAuthProfile(t *testing.T) {
	config := validConfig()
	config.AuthProfile = ""
	client := &fakeFilePoster{readFileBodies: true, responses: []httpmodule.Response{{StatusCode: 201, Body: `{"status":"Created"}`}}}
	publisher, env := newTestPublisher(t, &config, client)
	client.profileChecks = nil
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("original", &observedFileSource{body: `{"record_id":"record-1","correlation_id":"run-1","schema_version":"3.0.0"}`})
	env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return publisher.PublishRecord(ctx, scriptrt.NewFile("record.json", "original", "record"))
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if len(client.calls) != 1 || client.calls[0].auth != "" || len(client.profileChecks) != 0 {
		t.Fatalf("anonymous export consulted or sent an auth profile: calls=%v checks=%v", client.calls, client.profileChecks)
	}
}

func TestPublishUsesRecordedConfiguration(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%t", enabled), func(t *testing.T) {
			client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse()}}
			config := validConfig()
			var current *Config
			if !enabled {
				current = &config
			}
			publisher, env := newTestPublisher(t, current, client)
			recorded := workflowConfig{Enabled: enabled, Config: resolveTestConfig(t, config)}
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
			wantURL := recorded.Config.BaseURL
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
	env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: resolveTestConfig(t, validConfig())}).Once()
	started := 0
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		started++
		if info.ActivityType.Name != "screentest/publish_shared_result_store" {
			t.Errorf("activity = %s, want publication", info.ActivityType.Name)
		}
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return publisher.PublishDispatch(ctx, scriptrt.NewFile("dispatch.json", "results", "dispatch.json"))
	})
	publishErr := env.GetWorkflowError()
	assertNonRetryable(t, publishErr)
	if !strings.Contains(publishErr.Error(), "requires the HTTP module") || started != 1 {
		t.Fatalf("publish with missing HTTP dependency = %v, activities=%d; want one rejected activity", publishErr, started)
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
	for _, status := range []int{202, 301, 400, 401, 403, 404, 409, 413, 415, 422} {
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
	client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse()}}
	publisher, env := newTestPublisher(t, &config, client)
	document := scriptrt.NewFile("dispatch.json", "results", "dispatch.json")
	started := 0
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, args converter.EncodedValues) {
		started++
		var payload publishActivityArgs
		if decodeErr := args.Get(&payload); decodeErr != nil {
			t.Error(decodeErr)
		}
		if info.ActivityType.Name != "screentest/publish_shared_result_store" || payload.URL != config.BaseURL || payload.Kind != "dispatch" || payload.IDField != "message_id" || payload.AuthProfile != "uploader" || payload.Document == nil || *payload.Document != *document {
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
