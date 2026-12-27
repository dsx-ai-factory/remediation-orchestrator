// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

const publicationTestHash = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func newPublicationTestEnvironment(t *testing.T) (*testsuite.TestWorkflowEnvironment, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(io.MultiWriter(w, &logs), nil)
	}))))
	return suite.NewTestWorkflowEnvironment(), &logs
}

type publicationTestClient interface {
	HasAuthProfile(string) bool
	ValidateAuthProfileURL(string, string) error
	Post(workflow.Context, string, string, map[string]string, string, string, bool) (*httpmodule.Response, error)
	PostFile(context.Context, string, *scriptrt.File, map[string]string, string, string) (*httpmodule.Response, error)
}

type publicationTestPoster struct {
	responses map[string]httpmodule.Response
	calls     []string
	urls      []string
	bodies    []string
	errors    map[string]error
	err       error
}

func (*publicationTestPoster) HasAuthProfile(name string) bool {
	return name == "uploader"
}

func (p *publicationTestPoster) ValidateAuthProfileURL(name, _ string) error {
	if !p.HasAuthProfile(name) {
		return fmt.Errorf("unknown profile %q", name)
	}
	return nil
}

func (*publicationTestPoster) Post(workflow.Context, string, string, map[string]string, string, string, bool) (*httpmodule.Response, error) {
	return nil, fmt.Errorf("unexpected JSON POST in a document publication test")
}

func (p *publicationTestPoster) PostFile(ctx context.Context, endpoint string, document *scriptrt.File, _ map[string]string, _, _ string) (*httpmodule.Response, error) {
	reader, err := document.Open(ctx)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	var envelope struct {
		Kind    string `json:"s_document_kind"`
		Payload string `json:"ni_payload"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	var kind string
	switch envelope.Kind {
	case "dispatch":
		kind = routes.DispatchesPath
	case "result":
		kind = routes.RecordsPath
	default:
		return nil, fmt.Errorf("unexpected document kind %q", envelope.Kind)
	}
	p.calls = append(p.calls, kind)
	p.urls = append(p.urls, endpoint)
	p.bodies = append(p.bodies, envelope.Payload)
	if postErr := p.errors[kind]; postErr != nil {
		return nil, postErr
	}
	if p.err != nil {
		return nil, p.err
	}
	if response, ok := p.responses[kind]; ok {
		return &response, nil
	}
	return &httpmodule.Response{StatusCode: http.StatusCreated, Body: `{"status":"Created"}`}, nil
}

func publicationTestDocuments() preparedDispatchRecord {
	return preparedDispatchRecord{
		Record:         scriptrt.NewFile("record.json", "documents", "record.json"),
		RecordIdentity: sharedresultstore.DocumentIdentity{ID: "record-1", ContentHash: publicationTestHash},
	}
}

func configurePublicationTestModule(t *testing.T, env *testsuite.TestWorkflowEnvironment, m *Module, client publicationTestClient) {
	t.Helper()
	configurePublicationTestModuleWithConfig(t, env, m, client, publicationTestConfig())
}

func configurePublicationTestModuleWithConfig(t *testing.T, env *testsuite.TestWorkflowEnvironment, m *Module, client publicationTestClient, config *sharedresultstore.Config) {
	t.Helper()
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("documents", scriptrt.FileSourceFromFS(fstest.MapFS{
		"record.json": &fstest.MapFile{Data: []byte(`{"record_id":"record-1","correlation_id":"correlation-1","schema_version":"3.0.0"}`)},
	}))
	env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
	var err error
	w := workertest.NewRecordingWorker()
	m.sharedResultStore, err = sharedresultstore.New(config, client, w)
	if err != nil {
		t.Fatal(err)
	}
	for name, fn := range w.Activities {
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	m.prepareDispatchRecordFn = temporalutil.NewExecuteActivityFunc[prepareDispatchRecordArgs, preparedDispatchRecord](
		"screentest", "prepare_dispatch_record", nil, temporalutil.DefaultFastTimeout)
	env.RegisterActivityWithOptions(func(context.Context, prepareDispatchRecordArgs) (preparedDispatchRecord, error) {
		return publicationTestDocuments(), nil
	}, activity.RegisterOptions{Name: "screentest/prepare_dispatch_record"})
}

func publicationTestConfig() *sharedresultstore.Config {
	return &sharedresultstore.Config{BaseURL: "https://store.example.com/documents", AuthProfile: "uploader", Format: "envelope"}
}

func publicationTestDestination(t *testing.T) sharedresultstore.ResolvedConfig {
	t.Helper()
	destination, err := publicationTestConfig().Resolve()
	if err != nil {
		t.Fatal(err)
	}
	return destination
}

func TestDispatchValidationAndPublicationDoNotRequireObjectStorage(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("publishing=%t", enabled), func(t *testing.T) {
			poster := &publicationTestPoster{}
			publisher, err := sharedresultstore.New(publicationTestConfig(), poster, workertest.NewRecordingWorker())
			if err != nil {
				t.Fatal(err)
			}
			contract := testDispatchDocument(t, nil)
			activities := dispatchValidationTestActivities(contract)
			activities.publisher = publisher
			for attempt := range 2 {
				before := len(poster.calls)
				validated, err := activities.validateDispatchContract(t.Context(), dispatchValidationTestArgs([]string{"node-1"}))
				if err != nil || validated == nil || validated.CorrelationID != "correlation-1" {
					t.Fatalf("validated dispatch = %+v, error = %v", validated, err)
				}
				if len(poster.calls) != before {
					t.Fatal("validation made an upload request")
				}
				metadata, err := json.Marshal(validated)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(metadata), "example-test:smoke") || strings.Contains(string(metadata), "file_source") {
					t.Fatalf("validation returned document bytes or a temporary file: %s", metadata)
				}
				if enabled {
					_, err = activities.publishDispatch(t.Context(), publishDispatchArgs{RunID: "dispatch-run", Publication: publicationTestDestination(t)})
					if err != nil || len(poster.bodies) != attempt+1 || poster.bodies[attempt] != contract {
						t.Fatalf("publication changed the dispatch: bodies=%v, error=%v", poster.bodies, err)
					}
				}
			}
			if !enabled && len(poster.calls) != 0 {
				t.Fatalf("disabled publishing made requests: %v", poster.calls)
			}
		})
	}
}

func TestPublishDispatchReturnsDeliveryFailures(t *testing.T) {
	for _, test := range []struct {
		name         string
		status       int
		retryAfter   time.Duration
		requestError error
		canceled     bool
		nonRetryable bool
	}{
		{name: "unconfirmed storage", status: 201, nonRetryable: true},
		{name: "request deadline", requestError: context.DeadlineExceeded},
		{name: "long retry delay", status: 429, retryAfter: time.Minute, nonRetryable: true},
		{name: "canceled", canceled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			poster := &publicationTestPoster{responses: map[string]httpmodule.Response{}}
			if test.status != 0 {
				poster.responses[routes.DispatchesPath] = httpmodule.Response{StatusCode: test.status, RetryAfter: test.retryAfter}
			}
			poster.err = test.requestError
			if test.canceled {
				poster.err = temporal.NewCanceledError("request canceled")
			}
			publisher, err := sharedresultstore.New(publicationTestConfig(), poster, workertest.NewRecordingWorker())
			if err != nil {
				t.Fatal(err)
			}
			activities := dispatchValidationTestActivities(testDispatchDocument(t, nil))
			activities.publisher = publisher
			_, err = activities.publishDispatch(t.Context(), publishDispatchArgs{RunID: "dispatch-run", Publication: publicationTestDestination(t)})
			if test.canceled {
				if !temporal.IsCanceledError(err) {
					t.Fatalf("error = %v, want cancellation", err)
				}
				return
			}
			if err == nil {
				t.Fatal("publication failure was ignored")
			}
			var deliveryErr *temporal.ApplicationError
			nonRetryable := errors.As(err, &deliveryErr) && deliveryErr.NonRetryable()
			if nonRetryable != test.nonRetryable {
				t.Fatalf("delivery error = %v, want retryability=%t", err, !test.nonRetryable)
			}
		})
	}
}

func TestPublishDispatchResultRequiresResultFile(t *testing.T) {
	for _, test := range []struct {
		name      string
		result    *ValidatorResult
		wantError string
	}{
		{name: "missing result", wantError: "returned no result"},
		{name: "failed without record", result: &ValidatorResult{}},
		{name: "passed without record", result: &ValidatorResult{Result: true}, wantError: "passed but returned no result_record"},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			m := &Module{}
			poster := &publicationTestPoster{}
			configurePublicationTestModule(t, env, m, poster)
			destination := publicationTestDestination(t)
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return m.publishDispatchResult(ctx, &destination, testValidatedDispatch(), test.result)
			})
			err := env.GetWorkflowError()
			if test.wantError == "" && err != nil || test.wantError != "" && (err == nil || !strings.Contains(err.Error(), test.wantError)) {
				t.Fatalf("publication error = %v, want %q", err, test.wantError)
			}
			if len(poster.calls) != 0 {
				t.Fatalf("missing result file scheduled uploads: %v", poster.calls)
			}
		})
	}
}
