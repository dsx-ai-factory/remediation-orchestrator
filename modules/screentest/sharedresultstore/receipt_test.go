// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestEnvelopeReceipt(t *testing.T) {
	for _, test := range []struct {
		name, body string
		want       bool
	}{
		{"created", `{"status":"Created"}`, true},
		{"extra fields", `{"status":"Created","future":true}`, true},
		{"empty", "", false},
		{"login HTML", "<html>private-login-detail</html>", false},
		{"malformed", "{", false},
		{"wrong case", `{"STATUS":"Created"}`, false},
		{"wrong status", `{"status":"stored"}`, false},
		{"wrong type", `{"status":42}`, false},
		{"null", "null", false},
		{"trailing JSON", `{"status":"Created"} {}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := confirmedEnvelopeReceipt(test.body); got != test.want {
				t.Fatalf("receipt accepted=%t want=%t", got, test.want)
			}
		})
	}
}

func TestEnvelopeRejectsRedirectedLoginResponseFromHTTPActivity(t *testing.T) {
	for _, redirectStatus := range []int{http.StatusFound, http.StatusSeeOther} {
		t.Run(fmt.Sprint(redirectStatus), func(t *testing.T) {
			var uploads, logins atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/token":
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"access_token":"synthetic-token","token_type":"Bearer","expires_in":3600}`)
				case routes.RecordsPath:
					uploads.Add(1)
					if r.Method != http.MethodPost {
						t.Errorf("ingest method = %s, want POST", r.Method)
					}
					http.Redirect(w, r, "/login", redirectStatus)
				case "/login":
					logins.Add(1)
					if r.Method != http.MethodGet {
						t.Errorf("login redirect method = %s, want GET", r.Method)
					}
					fmt.Fprint(w, "<html>private-login-detail</html>")
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("results", scriptrt.FileSourceFromFS(fstest.MapFS{"record.json": &fstest.MapFile{Data: []byte(`{"record_id":"record-1","correlation_id":"run-1","schema_version":"3.0.0"}`)}}))
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
			w := workertest.NewRecordingWorker()
			httpModule, err := httpmodule.NewModule(&httpmodule.ModuleConfig{Auth: map[string]httpmodule.OAuthClientCredentials{
				"uploader": {TokenURL: server.URL + "/token", ClientID: "synthetic-client", ClientSecret: "synthetic-secret", AllowedURLPrefixes: []string{"https://results.example.com", server.URL + "/"}},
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
			// Only the recorded snapshot substitutes the local test server URL;
			// production constructor validation still requires HTTPS destinations.
			recorded := resolveTestConfig(t, config)
			recorded.BaseURL = server.URL + routes.RecordsPath + "?tenant=test-results"
			env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: recorded}).Once()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return publisher.PublishRecord(ctx, scriptrt.NewFile("record.json", "results", "record.json"))
			})
			publishErr := env.GetWorkflowError()
			assertNonRetryable(t, publishErr)
			if !strings.Contains(publishErr.Error(), "response did not confirm HTTP export acceptance") || strings.Contains(publishErr.Error(), "private-login-detail") || uploads.Load() != 1 || logins.Load() != 1 {
				t.Fatalf("redirect result = %v; uploads=%d logins=%d, want one real redirect followed by receipt rejection", publishErr, uploads.Load(), logins.Load())
			}
			env.AssertExpectations(t)
		})
	}
}
