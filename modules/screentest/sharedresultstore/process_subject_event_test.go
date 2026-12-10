// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
)

const eventTestRunID = "0193a3c2-7d4e-7b3a-9c1f-5e6d7c8b9a01"

var testProcess = EventProcess{Sender: "maestro/touchless", ScriptName: "e2e_touchless_pipeline.star", EntrypointName: "pipeline_main_live", Phase: "SNST"}

// publishedEvent is one POST to the envelope destination: the envelope's
// fields and its payload, both as sent and decoded
type publishedEvent struct {
	envelope map[string]any
	payload  map[string]any
	event    ProcessSubjectEvent
}

// eventTest runs body in a workflow against an envelope destination and
// returns every POST the client saw
func eventTest(t *testing.T, client *fakeFilePoster, body func(workflow.Context, *Publisher) error) ([]publishedEvent, error) {
	t.Helper()
	config := validConfig()
	client.readFileBodies = true
	publisher, env := newTestPublisher(t, &config, client)
	env.SetStartTime(time.Date(2026, 11, 5, 9, 0, 0, 123456789, time.UTC))
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		workflow.GetInfo(ctx).OriginalRunID = eventTestRunID
		return body(ctx, publisher)
	})
	published := make([]publishedEvent, 0, len(client.bodies))
	for _, posted := range client.bodies {
		var one publishedEvent
		if err := json.Unmarshal([]byte(posted), &one.envelope); err != nil {
			t.Fatalf("envelope: %v", err)
		}
		payload := []byte(one.envelope["ni_payload"].(string))
		if err := json.Unmarshal(payload, &one.payload); err != nil {
			t.Fatalf("payload: %v", err)
		}
		if err := json.Unmarshal(payload, &one.event); err != nil {
			t.Fatalf("payload: %v", err)
		}
		published = append(published, one)
	}
	return published, env.GetWorkflowError()
}

// An envelope destination is not the store, so an event naming the policy is
// published there and nothing is decided now
func TestDecideFitnessPublishesAnEventToAnEnvelopeDestination(t *testing.T) {
	client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse()}}
	var decision FitnessDecision
	published, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
		var err error
		decision, err = publisher.DecideFitness(ctx, testProcess, "domain.screen", "v1", testDomainSubject)
		return err
	})
	if err != nil {
		t.Fatalf("DecideFitness: %v", err)
	}
	if len(client.calls) != 1 || client.calls[0].endpoint != validConfig().BaseURL {
		t.Fatalf("POSTs = %+v, want one to the posting URL as configured", client.calls)
	}
	event, envelope := published[0].event, published[0].envelope
	if event.MessageID == "" || decision != (FitnessDecision{MessageID: event.MessageID}) {
		t.Errorf("decision = %+v, want only the event's message id %q", decision, event.MessageID)
	}
	want := ProcessSubjectEvent{
		SchemaVersion: ProcessSubjectEventSchemaVersion,
		MessageID:     event.MessageID,
		SentAt:        "2026-11-05T09:00:00.123456789Z",
		Process:       testProcess,
		Status:        ProcessStatusFinished,
		Policies:      []FitnessPolicyRef{{PolicyID: "domain.screen", PolicyVersion: "v1"}},
		Subject:       testDomainSubject,
	}
	if !reflect.DeepEqual(event, want) {
		t.Errorf("event = %+v, want %+v", event, want)
	}
	// an event belongs to no run, so nothing correlates it
	if _, present := envelope["s_correlation_id"]; present {
		t.Errorf("envelope s_correlation_id = %v, want none", envelope["s_correlation_id"])
	}
	for field, value := range map[string]string{
		"s_document_kind":  ProcessSubjectEventKind,
		"s_document_id":    event.MessageID,
		"s_schema_version": ProcessSubjectEventSchemaVersion,
	} {
		if envelope[field] != value {
			t.Errorf("envelope %s = %v, want %s", field, envelope[field], value)
		}
	}
}

// A retried publication carries the same message id
func TestSubjectEventKeepsItsIDAcrossRetries(t *testing.T) {
	client := &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: http.StatusServiceUnavailable}, acceptedResponse()}}
	published, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
		_, err := publisher.DecideFitness(ctx, testProcess, "domain.screen", "v1", testDomainSubject)
		return err
	})
	if err != nil {
		t.Fatalf("DecideFitness: %v", err)
	}
	if len(published) != 2 {
		t.Fatalf("POSTs = %d, want a retry", len(published))
	}
	if first, second := published[0].envelope["s_document_id"], published[1].envelope["s_document_id"]; first != second {
		t.Errorf("ids = %v, %v; want the same id on retry", first, second)
	}
}

// A reset starts a new run that replays the publications it inherited, so
// the id follows the original run and still names the published document
func TestSubjectEventKeepsItsIDAcrossAReset(t *testing.T) {
	var ids []string
	for _, runID := range []string{eventTestRunID, "0193a3c2-7d4e-7b3a-9c1f-5e6d7c8b9a02"} {
		client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse()}}
		_, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
			workflow.GetInfo(ctx).WorkflowExecution.RunID = runID
			decision, err := publisher.DecideFitness(ctx, testProcess, "domain.screen", "v1", testDomainSubject)
			ids = append(ids, decision.MessageID)
			return err
		})
		if err != nil {
			t.Fatalf("DecideFitness: %v", err)
		}
	}
	if ids[0] == "" || ids[0] != ids[1] {
		t.Errorf("message ids = %q, want the same id in the reset run", ids)
	}
}

// A destination that refuses the event leaves nothing to report as asked
func TestDecideFitnessFailsWhenTheEventIsNotPublished(t *testing.T) {
	client := &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: http.StatusBadRequest}}}
	decision := FitnessDecision{MessageID: "unset"}
	_, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
		var err error
		decision, err = publisher.DecideFitness(ctx, testProcess, "domain.screen", "v1", testDomainSubject)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "publish the process subject event") {
		t.Errorf("DecideFitness = %v, want the failed publication", err)
	}
	if decision != (FitnessDecision{}) {
		t.Errorf("decision = %+v, want none for an event that was not published", decision)
	}
}

// Events asked for at the same moment each get their own id when the
// subject, the policy or its version differs
func TestSubjectEventIDsDifferBySubjectAndPolicy(t *testing.T) {
	other := testDomainSubject
	other.Target = v3.Target{
		TargetIdentifiers: []v3.TargetIdentifier{{TargetID: "domain-b", TargetIDType: v3.TargetIDTypeName}},
		TargetType:        v3.TargetTypeDomain,
	}
	for _, test := range []struct {
		name, policyID, policyVersion string
		subject                       FitnessSubject
	}{
		{"subject", "domain.screen", "v1", other},
		{"policy id", "domain.burn", "v1", testDomainSubject},
		{"policy version", "domain.screen", "v2", testDomainSubject},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse(), acceptedResponse()}}
			var first, second FitnessDecision
			_, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
				var err error
				if first, err = publisher.DecideFitness(ctx, testProcess, "domain.screen", "v1", testDomainSubject); err != nil {
					return err
				}
				second, err = publisher.DecideFitness(ctx, testProcess, test.policyID, test.policyVersion, test.subject)
				return err
			})
			if err != nil {
				t.Fatalf("DecideFitness: %v", err)
			}
			if first.MessageID == "" || first.MessageID == second.MessageID {
				t.Errorf("message ids = %q, %q; want one per %s", first.MessageID, second.MessageID, test.name)
			}
		})
	}
}

// An event naming no policy only reports the status, so its payload has no
// fitness_policies key for a reader to act on
func TestSubjectEventNamingNoPolicyOmitsTheList(t *testing.T) {
	client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse()}}
	published, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
		_, err := publisher.publishSubjectEvent(ctx, workflowConfig{Enabled: true, Config: validConfig()}, testProcess, ProcessStatusFinished, nil, testDomainSubject)
		return err
	})
	if err != nil || len(published) != 1 {
		t.Fatalf("publishSubjectEvent = %v with %d POSTs, want one event", err, len(published))
	}
	payload := published[0].payload
	if _, present := payload["fitness_policies"]; present {
		t.Errorf("payload fitness_policies = %v, want the key omitted", payload["fitness_policies"])
	}
	if payload["status"] != ProcessStatusFinished || payload["message_id"] == "" {
		t.Errorf("payload = %v, want the status and a message id", payload)
	}
}

// A reader cannot tell whose process an unsigned event reports on
func TestSubjectEventRequiresASender(t *testing.T) {
	client := &fakeFilePoster{}
	published, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
		_, err := publisher.DecideFitness(ctx, EventProcess{ScriptName: "e2e_touchless_pipeline.star"}, "domain.screen", "v1", testDomainSubject)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "names no sender") || len(published) != 0 {
		t.Errorf("DecideFitness = %v with %d POSTs, want a refusal before any", err, len(published))
	}
}

// The payload has exactly the fields of the example its reader is tested against
func TestSubjectEventMatchesTheReadersExample(t *testing.T) {
	data, err := os.ReadFile("testdata/process_subject_event.json")
	if err != nil {
		t.Fatal(err)
	}
	var example ProcessSubjectEvent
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
