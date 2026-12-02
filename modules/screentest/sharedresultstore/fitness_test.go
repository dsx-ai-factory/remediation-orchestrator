// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

var testDomainSubject = FitnessSubject{
	Target: v3.Target{
		TargetIdentifiers: []v3.TargetIdentifier{{TargetID: "domain-a", TargetIDType: v3.TargetIDTypeName}},
		TargetType:        v3.TargetTypeDomain,
	},
	Members: []FitnessSubject{{Target: v3.Target{
		TargetIdentifiers: []v3.TargetIdentifier{{TargetID: "SN0001", TargetIDType: v3.TargetIDTypeRegistryID}},
		TargetType:        v3.TargetTypeNode,
	}}},
}

// directConfig posts to the store itself, so a decision is made when asked
func directConfig() Config {
	config := validConfig()
	config.Format = "raw"
	return config
}

func decideTest(t *testing.T, config *Config, client *fakeFilePoster) (FitnessDecision, error) {
	t.Helper()
	publisher, env := newTestPublisher(t, config, client)
	var decision FitnessDecision
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		decision, err = publisher.DecideFitness(ctx, "domain.screen", "v1", testDomainSubject)
		return err
	})
	return decision, env.GetWorkflowError()
}

// The store gathers the evidence itself, so the request carries only the
// policy reference and the subject
func TestDecideFitnessPostsThePolicyAndSubject(t *testing.T) {
	config := directConfig()
	client := &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: http.StatusCreated, Body: `{"record_id":"fdr-1","fitness_verdict":"NOT_FIT"}`}}}
	decision, err := decideTest(t, &config, client)
	if err != nil {
		t.Fatalf("DecideFitness: %v", err)
	}
	if decision != (FitnessDecision{RecordID: "fdr-1", Verdict: v3.FitnessVerdictNotFit}) {
		t.Errorf("decision = %+v, want the kept record's id and verdict", decision)
	}
	if len(client.calls) != 1 || len(client.bodies) != 1 {
		t.Fatalf("POSTs = %d, want 1", len(client.calls))
	}
	call := client.calls[0]
	wantURL := "https://results.example.com/prefix" + routes.FitnessDecisionsPath + "?tenant=shared+tenant+%26other%3D1&source=screen%2Ftest"
	if call.endpoint != wantURL || call.auth != "uploader" || call.contentType != "application/json" {
		t.Errorf("POST = %+v, want %s with the auth profile and JSON", call, wantURL)
	}
	want, err := json.Marshal(map[string]any{
		"policy_ref": map[string]string{"policy_id": "domain.screen", "policy_version": "v1"},
		"subject":    testDomainSubject,
	})
	if err != nil {
		t.Fatal(err)
	}
	if client.bodies[0] != string(want) {
		t.Errorf("body = %s, want %s", client.bodies[0], want)
	}
}

func TestConfiguredReadsTheRecordedConfiguration(t *testing.T) {
	config := validConfig()
	for _, test := range []struct {
		name   string
		config *Config
		want   bool
	}{{"configured", &config, true}, {"not configured", nil, false}} {
		t.Run(test.name, func(t *testing.T) {
			publisher, env := newTestPublisher(t, test.config, &fakeFilePoster{})
			var configured bool
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				var err error
				configured, err = publisher.Configured(ctx)
				return err
			})
			if err := env.GetWorkflowError(); err != nil || configured != test.want {
				t.Errorf("Configured() = %t, %v; want %t", configured, err, test.want)
			}
		})
	}
}

// An error lands in workflow history, so a refusal carries the store's own
// reason and never the response body, which can be a proxy's HTML page
func TestDecideFitnessFailsWithoutAKeptDecision(t *testing.T) {
	config := directConfig()
	answering := func(status int, body string) *fakeFilePoster {
		return &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: status, Body: body}}}
	}
	for _, test := range []struct {
		name    string
		config  *Config
		client  *fakeFilePoster
		want    string
		notWant string
	}{
		{"no store configured", nil, &fakeFilePoster{}, "no shared result store is configured", ""},
		{"connection failed", &config, &fakeFilePoster{err: errors.New("connection refused")}, "ask the shared result store for a fitness decision: connection refused", ""},
		{"refused with a reason", &config, answering(http.StatusUnprocessableEntity, `{"error":"policy judges a NODE, but the subject is a DOMAIN"}`), "HTTP 422: policy judges a NODE", ""},
		{"refused without a reason", &config, answering(http.StatusServiceUnavailable, "<html>upstream unavailable</html>"), "with HTTP 503", "HTTP 503: "},
		{"201 that is not JSON", &config, answering(http.StatusCreated, "<html>sign in</html>"), "has no record_id or fitness_verdict to read", ""},
		{"201 with no verdict", &config, answering(http.StatusCreated, `{"record_id":"fdr-1"}`), "has no record_id or fitness_verdict to read", ""},
		{"201 with no record_id", &config, answering(http.StatusCreated, `{"fitness_verdict":"FIT"}`), "has no record_id or fitness_verdict to read", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := decideTest(t, test.config, test.client)
			if err == nil || !strings.Contains(err.Error(), test.want) || test.notWant != "" && strings.Contains(err.Error(), test.notWant) {
				t.Errorf("DecideFitness = %v, want an error containing %q and not %q", err, test.want, test.notWant)
			}
			if test.config == nil && len(test.client.calls) != 0 {
				t.Errorf("POSTs = %d with no store configured, want none", len(test.client.calls))
			}
		})
	}
}

// A worker replaying a history that recorded the store as enabled may have no
// HTTP module; the decision then fails before any request
func TestDecideFitnessWithoutTheHTTPModule(t *testing.T) {
	config := directConfig()
	publisher, env := newTestPublisher(t, &config, &fakeFilePoster{})
	publisher.client = nil
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := publisher.DecideFitness(ctx, "domain.screen", "v1", testDomainSubject)
		return err
	})
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "require the HTTP module") {
		t.Errorf("DecideFitness without the HTTP module = %v, want a refusal naming it", err)
	}
}

const requestTestRunID = "0193a3c2-7d4e-7b3a-9c1f-5e6d7c8b9a01"

// requestTest asks for a decision through an envelope destination and returns
// the published envelope's fields and its decoded payload
func requestTest(t *testing.T, client *fakeFilePoster) (FitnessDecision, map[string]any, FitnessRequest, error) {
	t.Helper()
	config := validConfig()
	client.readFileBodies = true
	publisher, env := newTestPublisher(t, &config, client)
	// the fraction of a second must not reach sent_at
	env.SetStartTime(time.Date(2026, 11, 5, 9, 0, 0, 123456789, time.UTC))
	var decision FitnessDecision
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		workflow.GetInfo(ctx).WorkflowExecution.RunID = requestTestRunID
		var err error
		decision, err = publisher.DecideFitness(ctx, "domain.screen", "v1", testDomainSubject)
		return err
	})
	if err := env.GetWorkflowError(); err != nil || len(client.bodies) == 0 {
		return decision, nil, FitnessRequest{}, err
	}
	var envelope map[string]any
	if err := json.Unmarshal([]byte(client.bodies[len(client.bodies)-1]), &envelope); err != nil {
		t.Fatalf("envelope: %v", err)
	}
	var request FitnessRequest
	if err := json.Unmarshal([]byte(envelope["ni_payload"].(string)), &request); err != nil {
		t.Fatalf("payload: %v", err)
	}
	return decision, envelope, request, nil
}

// An envelope destination is not the store, so the request is published
// there and nothing is decided now
func TestDecideFitnessPublishesARequestToAnEnvelopeDestination(t *testing.T) {
	client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse()}}
	decision, envelope, request, err := requestTest(t, client)
	if err != nil {
		t.Fatalf("DecideFitness: %v", err)
	}
	if len(client.calls) != 1 || client.calls[0].endpoint != validConfig().BaseURL {
		t.Fatalf("POSTs = %+v, want one to the posting URL as configured", client.calls)
	}
	if decision.RecordID != "" || decision.Verdict != "" || decision.MessageID != request.MessageID {
		t.Errorf("decision = %+v, want only the request's message id %s", decision, request.MessageID)
	}
	want := FitnessRequest{
		SchemaVersion: FitnessRequestSchemaVersion,
		MessageID:     request.MessageID,
		SentAt:        "2026-11-05T09:00:00Z",
		Policies:      []FitnessPolicyRef{{PolicyID: "domain.screen", PolicyVersion: "v1"}},
		Subject:       testDomainSubject,
	}
	if !reflect.DeepEqual(request, want) {
		t.Errorf("request = %+v, want %+v", request, want)
	}
	if request.MessageID == "" {
		t.Error("the request has no message id")
	}
	// a fitness request belongs to no run, so nothing correlates it
	if _, present := envelope["s_correlation_id"]; present {
		t.Errorf("envelope s_correlation_id = %v, want none", envelope["s_correlation_id"])
	}
	for field, value := range map[string]string{
		"s_document_kind":  FitnessRequestKind,
		"s_document_id":    request.MessageID,
		"s_schema_version": FitnessRequestSchemaVersion,
	} {
		if envelope[field] != value {
			t.Errorf("envelope %s = %v, want %s", field, envelope[field], value)
		}
	}
}

// A retried publication carries the same message id
func TestFitnessRequestKeepsItsIDAcrossRetries(t *testing.T) {
	client := &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: http.StatusServiceUnavailable}, acceptedResponse()}}
	_, _, _, err := requestTest(t, client)
	if err != nil {
		t.Fatalf("DecideFitness: %v", err)
	}
	if len(client.bodies) != 2 {
		t.Fatalf("POSTs = %d, want a retry", len(client.bodies))
	}
	ids := make([]any, 0, 2)
	for _, body := range client.bodies {
		var envelope map[string]any
		if err := json.Unmarshal([]byte(body), &envelope); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, envelope["s_document_id"])
	}
	if ids[0] != ids[1] {
		t.Errorf("ids = %v, want the same id on retry", ids)
	}
}

// Two domains asked about at the same moment get their own requests
func TestFitnessRequestIDsDifferBySubject(t *testing.T) {
	config := validConfig()
	client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse(), acceptedResponse()}}
	publisher, env := newTestPublisher(t, &config, client)
	other := testDomainSubject
	other.Target = v3.Target{
		TargetIdentifiers: []v3.TargetIdentifier{{TargetID: "domain-b", TargetIDType: v3.TargetIDTypeName}},
		TargetType:        v3.TargetTypeDomain,
	}
	var first, second FitnessDecision
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		workflow.GetInfo(ctx).WorkflowExecution.RunID = requestTestRunID
		var err error
		if first, err = publisher.DecideFitness(ctx, "domain.screen", "v1", testDomainSubject); err != nil {
			return err
		}
		second, err = publisher.DecideFitness(ctx, "domain.screen", "v1", other)
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("DecideFitness: %v", err)
	}
	if first.MessageID == "" || first.MessageID == second.MessageID {
		t.Errorf("message ids = %q, %q; want one per subject", first.MessageID, second.MessageID)
	}
}

// One domain asked about under two policies gets a request for each
func TestFitnessRequestIDsDifferByPolicy(t *testing.T) {
	config := validConfig()
	client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse(), acceptedResponse()}}
	publisher, env := newTestPublisher(t, &config, client)
	var first, second FitnessDecision
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		workflow.GetInfo(ctx).WorkflowExecution.RunID = requestTestRunID
		var err error
		if first, err = publisher.DecideFitness(ctx, "domain.screen", "v1", testDomainSubject); err != nil {
			return err
		}
		second, err = publisher.DecideFitness(ctx, "domain.screen", "v2", testDomainSubject)
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("DecideFitness: %v", err)
	}
	if first.MessageID == "" || first.MessageID == second.MessageID {
		t.Errorf("message ids = %q, %q; want one per policy", first.MessageID, second.MessageID)
	}
}

// The payload has exactly the fields of the example its reader is tested against
func TestFitnessRequestMatchesTheReadersExample(t *testing.T) {
	data, err := os.ReadFile("testdata/fitness_request.json")
	if err != nil {
		t.Fatal(err)
	}
	var example FitnessRequest
	if err = json.Unmarshal(data, &example); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(example)
	if err != nil {
		t.Fatal(err)
	}
	var fromExample, fromStruct map[string]any
	if err = json.Unmarshal(data, &fromExample); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(encoded, &fromStruct); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fromExample, fromStruct) {
		t.Errorf("example round trip = %v, want %v: the payload and the example disagree", fromStruct, fromExample)
	}
}
