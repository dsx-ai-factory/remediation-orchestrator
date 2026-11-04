// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestPhaseRunnerRecordsPathMismatchIsPublicationFailureBeforeValidator(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	client, err := httpmodule.NewModule(&httpmodule.ModuleConfig{Auth: map[string]httpmodule.OAuthClientCredentials{
		"uploader": {
			TokenURL: server.URL + "/token", ClientID: "synthetic-client", ClientSecret: "synthetic-secret",
			AllowedURLPrefixes: []string{server.URL + routes.DispatchesPath},
		},
	}}, workertest.NewRecordingWorker())
	if err != nil {
		t.Fatal(err)
	}
	env, logs := newPublicationTestEnvironment(t)
	m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: true, ResultRecord: publicationTestDocuments().Record})
	configurePublicationTestModuleWithConfig(t, env, m, client, &sharedresultstore.Config{
		BaseURL: server.URL + "?tenant=shared", AuthProfile: "uploader",
	})
	var publicationError error
	env.SetOnActivityCompletedListener(func(info *activity.Info, _ converter.EncodedValue, err error) {
		if info.ActivityType.Name == "screentest/publish_dispatch" {
			publicationError = err
		}
	})
	ops := m.wfOps.(WorkflowOps)
	start := ops.ExecuteChildWorkflowFn
	ops.ExecuteChildWorkflowFn = func(ctx workflow.Context, req core.WorkflowExecutionRequest) (*core.ChildWorkflowResult, error) {
		var deliveryError *temporal.ApplicationError
		if !errors.As(publicationError, &deliveryError) || !deliveryError.NonRetryable() || !strings.Contains(deliveryError.Message(), routes.RecordsPath) {
			t.Errorf("records-path mismatch was not reported as a publication failure before validator start: %v", publicationError)
		}
		return start(ctx, req)
	}
	m.wfOps = ops
	env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
		return PhaseRunnerWorkflow_v1(ctx, m, phaseUploadTestInput(t))
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("records-path mismatch failed the phase: %v", err)
	}
	var result PhaseRunResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatal(err)
	}
	group := result.Results["group-1"]
	if state.childStarts != 1 || group.Error != "" || group.ValidatorResult == nil || !group.ValidatorResult.Result || len(group.NodeResults) != 0 {
		t.Fatalf("records-path mismatch changed test execution or verdict: starts=%d, group=%+v", state.childStarts, group)
	}
	if !strings.Contains(logs.String(), `level=WARN msg="failed to publish validated dispatch"`) || !strings.Contains(logs.String(), routes.RecordsPath) {
		t.Fatalf("records-path failure did not produce a local warning: %s", logs.String())
	}
	if result.DispatchPublication == nil || result.DispatchPublication.Dispatch != testValidatedDispatch() || result.DispatchPublication.Config.BaseURL != server.URL+"?tenant=shared" {
		t.Fatalf("destination validation failure lost publication handoff: %+v", result.DispatchPublication)
	}
	if len(state.validation) != 1 || requests.Load() != 0 {
		t.Fatalf("invalid destination caused retries or HTTP requests: validations=%d, requests=%d", len(state.validation), requests.Load())
	}
	completion := state.checkpoints[len(state.checkpoints)-1]
	if completion.Status != ScreenTestRunStatusCompleted || completion.TestStatus != HostStatusPassed || completion.Error != nil {
		t.Fatalf("publication failure changed the passed group checkpoint: %+v", completion)
	}
	if state.events[len(state.events)-1].EventType != history.EventTypePassed {
		t.Fatalf("publication failure changed phase event: %+v", state.events)
	}
}
