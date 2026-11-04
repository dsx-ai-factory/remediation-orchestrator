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

func TestPublishRejectsInvalidIngestReceipt(t *testing.T) {
	record := storedRecordResponse().Body
	dispatch := storedDispatchResponse().Body
	duplicate := duplicateDispatchResponse().Body
	for _, test := range []struct {
		name   string
		path   string
		status int
		body   string
	}{
		{"empty", routes.RecordsPath, 201, ""},
		{"login HTML", routes.RecordsPath, 200, "<html>private-login-detail</html>"},
		{"malformed", routes.RecordsPath, 201, "{private-response-detail"},
		{"null", routes.RecordsPath, 201, "null"},
		{"boolean", routes.RecordsPath, 201, "true"},
		{"number", routes.RecordsPath, 201, "123"},
		{"string", routes.RecordsPath, 201, `"stored"`},
		{"array", routes.RecordsPath, 201, "[" + record + "]"},
		{"empty object", routes.RecordsPath, 201, "{}"},
		{"trailing JSON", routes.RecordsPath, 201, record + " {}"},
		{"wrong status", routes.RecordsPath, 201, strings.Replace(record, `"stored"`, `"duplicate"`, 1)},
		{"wrong status type", routes.RecordsPath, 201, strings.Replace(record, `"stored"`, "true", 1)},
		{"missing status", routes.RecordsPath, 201, strings.Replace(record, `"status"`, `"other_status"`, 1)},
		{"wrong status key case", routes.RecordsPath, 201, strings.Replace(record, `"status"`, `"STATUS"`, 1)},
		{"missing ID", routes.RecordsPath, 201, strings.Replace(record, `"record_id"`, `"other_id"`, 1)},
		{"empty ID", routes.RecordsPath, 201, strings.Replace(record, "arbitrary-record-id", "", 1)},
		{"oversized ID", routes.RecordsPath, 201, strings.Replace(record, "arbitrary-record-id", strings.Repeat("a", 257), 1)},
		{"NUL ID", routes.RecordsPath, 201, strings.Replace(record, "arbitrary-record-id", `bad\u0000id`, 1)},
		{"wrong ID type", routes.RecordsPath, 201, strings.Replace(record, `"arbitrary-record-id"`, "123", 1)},
		{"null ID", routes.RecordsPath, 201, strings.Replace(record, `"arbitrary-record-id"`, "null", 1)},
		{"missing hash", routes.RecordsPath, 201, strings.Replace(record, `"content_hash"`, `"other_hash"`, 1)},
		{"wrong hash prefix", routes.RecordsPath, 201, strings.Replace(record, "sha256:", "sha512:", 1)},
		{"short hash", routes.RecordsPath, 201, strings.Replace(record, receiptContentHash, "sha256:abcdef", 1)},
		{"uppercase hash", routes.RecordsPath, 201, strings.Replace(record, receiptContentHash, "sha256:"+strings.ToUpper(receiptContentHash[len("sha256:"):]), 1)},
		{"nonhex hash", routes.RecordsPath, 201, strings.Replace(record, receiptContentHash, "sha256:g"+receiptContentHash[len("sha256:")+1:], 1)},
		{"wrong hash type", routes.RecordsPath, 201, strings.Replace(record, `"`+receiptContentHash+`"`, "123", 1)},
		{"record receives dispatch", routes.RecordsPath, 201, dispatch},
		{"dispatch receives record", routes.DispatchesPath, 201, record},
		{"record 200 stored", routes.RecordsPath, 200, record},
		{"dispatch 200 stored", routes.DispatchesPath, 200, dispatch},
		{"dispatch 201 duplicate", routes.DispatchesPath, 201, duplicate},
		{"dispatch dry run", routes.DispatchesPath, 200, strings.Replace(dispatch, `"stored"`, `"dry_run"`, 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validConfig()
			client := &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: test.status, Body: test.body}}}
			publisher, env := newTestPublisher(t, &config, client)
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return publisher.publish(ctx, test.path, scriptrt.NewFile("document.json", "results", "document.json"))
			})
			publishErr := env.GetWorkflowError()
			assertNonRetryable(t, publishErr)
			if !strings.Contains(publishErr.Error(), "response did not confirm storage") || strings.Contains(publishErr.Error(), "private-") || len(client.calls) != 1 {
				t.Fatalf("receipt rejection = %v; calls=%d, want generic failure without retry or response details", publishErr, len(client.calls))
			}
		})
	}
}

func TestIngestReceiptAllowsForwardCompatibleFieldsAndStoreIDs(t *testing.T) {
	for _, test := range []struct {
		name     string
		path     string
		response httpmodule.Response
	}{
		{"extra fields", routes.RecordsPath, httpmodule.Response{StatusCode: 201, Body: strings.TrimSuffix(storedRecordResponse().Body, "}") + `,"future_field":{"enabled":true}}`}},
		{"256 byte ID", routes.RecordsPath, httpmodule.Response{StatusCode: 201, Body: strings.Replace(storedRecordResponse().Body, "arbitrary-record-id", strings.Repeat("a", 256), 1)}},
		{"non UUID dispatch ID", routes.DispatchesPath, httpmodule.Response{StatusCode: 201, Body: strings.Replace(storedDispatchResponse().Body, "arbitrary-message-id", "caller-defined/id:1", 1)}},
		{"store permits whitespace ID", routes.RecordsPath, httpmodule.Response{StatusCode: 201, Body: strings.Replace(storedRecordResponse().Body, "arbitrary-record-id", " ", 1)}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if !confirmedIngestReceipt(test.path, &test.response, nil) {
				t.Fatal("valid receiver receipt was rejected")
			}
		})
	}
}

func TestPublishRejectsRedirectedLoginResponseFromHTTPActivity(t *testing.T) {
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
			registry.Register("results", scriptrt.FileSourceFromFS(fstest.MapFS{"record.json": &fstest.MapFile{Data: []byte(`{"record":"synthetic"}`)}}))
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
			config.BaseURL = server.URL + "?tenant=test-results"
			env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: config}).Once()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return publisher.PublishRecord(ctx, scriptrt.NewFile("record.json", "results", "record.json"))
			})
			publishErr := env.GetWorkflowError()
			assertNonRetryable(t, publishErr)
			if !strings.Contains(publishErr.Error(), "response did not confirm storage") || strings.Contains(publishErr.Error(), "private-login-detail") || uploads.Load() != 1 || logins.Load() != 1 {
				t.Fatalf("redirect result = %v; uploads=%d logins=%d, want one real redirect followed by receipt rejection", publishErr, uploads.Load(), logins.Load())
			}
			env.AssertExpectations(t)
		})
	}
}
