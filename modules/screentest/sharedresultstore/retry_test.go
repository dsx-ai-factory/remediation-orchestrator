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
	"time"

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

type observedFileSource struct {
	body   string
	onOpen func(context.Context) error
	opens  atomic.Int32
	closes atomic.Int32
}

func (s *observedFileSource) OpenFile(ctx context.Context, _, _ string) (io.ReadCloser, error) {
	if s.onOpen != nil {
		if err := s.onOpen(ctx); err != nil {
			return nil, err
		}
	}
	s.opens.Add(1)
	return &observedFileReader{Reader: strings.NewReader(s.body), source: s}, nil
}

type observedFileReader struct {
	io.Reader
	source *observedFileSource
	closed atomic.Bool
}

func (r *observedFileReader) Close() error {
	if r.closed.CompareAndSwap(false, true) {
		r.source.closes.Add(1)
	}
	return nil
}

func TestPublishRetriesWithinDedicatedActivity(t *testing.T) {
	for _, test := range []struct {
		name           string
		status         int
		failures       int32
		retryAfter     string
		cancel         bool
		wantAttempts   int32
		wantError      bool
		wantBudgetStop bool
	}{
		{name: "timeout then success", status: 408, failures: 1, wantAttempts: 2},
		{name: "rate limit then success", status: 429, failures: 1, retryAfter: "2", wantAttempts: 2},
		{name: "server error then success", status: 500, failures: 1, wantAttempts: 2},
		{name: "last 5xx then success", status: 599, failures: 1, wantAttempts: 2},
		{name: "attempt limit", status: 503, failures: 10, wantAttempts: 3, wantError: true},
		{name: "Retry-After exceeds upload budget", status: 429, failures: 10, retryAfter: "60", wantAttempts: 1, wantError: true, wantBudgetStop: true},
		{name: "permanent rejection", status: 403, failures: 10, wantAttempts: 1, wantError: true},
		{name: "cancel during backoff", status: 503, failures: 10, cancel: true, wantAttempts: 1, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			const documentBody = `{"record_id":"record-1","correlation_id":"run-1","schema_version":"3.0.0","synthetic_record":"read-inside-each-attempt"}`
			var attempts, tokenRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/token" {
					tokenRequests.Add(1)
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"access_token":"synthetic-token","token_type":"Bearer","expires_in":3600}`)
					return
				}
				if r.URL.Path != routes.RecordsPath || r.Method != http.MethodPost || r.URL.Query().Get("tenant") != "test-results" || r.Header.Get("Authorization") != "Bearer synthetic-token" {
					t.Errorf("unexpected upload method, route, tenant, or auth header")
				}
				body, err := io.ReadAll(r.Body)
				var envelope publicationEnvelope
				decodeErr := json.Unmarshal(body, &envelope)
				if err != nil || decodeErr != nil || envelope.Payload != documentBody {
					t.Errorf("upload body = %q, error = %v, want reopened document", body, err)
				}
				if attempts.Add(1) <= test.failures {
					if test.retryAfter != "" {
						w.Header().Set("Retry-After", test.retryAfter)
					}
					w.WriteHeader(test.status)
					fmt.Fprint(w, "synthetic-private-response")
					return
				}
				w.WriteHeader(http.StatusCreated)
				fmt.Fprint(w, acceptedResponse().Body)
			}))
			t.Cleanup(server.Close)
			registry := scriptrt.NewFileSourceRegistry()
			source := &observedFileSource{body: documentBody}
			registry.Register("results", source)
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
			w := workertest.NewRecordingWorker()
			httpModule, err := httpmodule.NewModule(&httpmodule.ModuleConfig{Auth: map[string]httpmodule.OAuthClientCredentials{
				"uploader": {TokenURL: server.URL + "/token", ClientID: "synthetic-client", ClientSecret: "synthetic-secret", AllowedURLPrefixes: []string{"https://results.example.com", server.URL}},
			}}, w)
			if err != nil {
				t.Fatal(err)
			}
			config := validConfig()
			publisher, err := New(&config, httpModule, w)
			if err != nil {
				t.Fatal(err)
			}
			registerTestActivities(env, w)
			recorded := resolveTestConfig(t, config)
			recorded.BaseURL = server.URL + routes.RecordsPath + "?tenant=test-results"
			env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: recorded}).Once()
			activityID := ""
			env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
				if info.ActivityType.Name != "screentest/publish_shared_result_store" || info.ScheduleToCloseTimeout != 30*time.Second {
					t.Errorf("activity = %s, timeout=%v, want dedicated upload with 30s total budget", info.ActivityType.Name, info.ScheduleToCloseTimeout)
				}
				if activityID == "" {
					activityID = info.ActivityID
				} else if activityID != info.ActivityID {
					t.Error("publisher scheduled another activity instead of retrying the original")
				}
			})
			if test.cancel {
				env.RegisterDelayedCallback(env.CancelWorkflow, 500*time.Millisecond)
			}
			started := env.Now()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return publisher.PublishRecord(ctx, scriptrt.NewFile("record.json", "results", "record.json"))
			})
			publishErr := env.GetWorkflowError()
			if (publishErr != nil) != test.wantError || attempts.Load() != test.wantAttempts {
				t.Fatalf("publish error = %v; attempts = %d, want error=%t and %d attempts", publishErr, attempts.Load(), test.wantError, test.wantAttempts)
			}
			if test.cancel && !temporal.IsCanceledError(publishErr) {
				t.Fatalf("publish error = %v, want cancellation", publishErr)
			}
			if test.wantBudgetStop {
				var activityErr *temporal.ActivityError
				var applicationErr *temporal.ApplicationError
				if !errors.As(publishErr, &activityErr) || !errors.As(activityErr.Unwrap(), &applicationErr) || applicationErr.Type() != "ResultStoreRetryableStatus" {
					t.Fatalf("publish error = %v, want failed HTTP attempt without an out-of-budget retry", publishErr)
				}
				if elapsed := env.Now().Sub(started); elapsed > 30*time.Second {
					t.Fatalf("upload took %v, exceeding its 30s budget", elapsed)
				}
			}
			if test.retryAfter == "2" && env.Now().Sub(started) < 2*time.Second {
				t.Fatal("Temporal ignored Retry-After")
			}
			if tokenRequests.Load() != 1 || source.opens.Load() != attempts.Load() || source.closes.Load() != attempts.Load() {
				t.Errorf("tokens=%d opens=%d closes=%d, want one cached token and one file open/close per POST (%d)", tokenRequests.Load(), source.opens.Load(), source.closes.Load(), attempts.Load())
			}
			if publishErr != nil && strings.Contains(publishErr.Error(), "synthetic-private-response") {
				t.Fatal("publish error included the response body")
			}
			env.AssertExpectations(t)
		})
	}
}
