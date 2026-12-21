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

const testMessage = "SNST finished"

var testSender = EventSender{
	T4: "NRO", T3: "Screentest Touchless Pipeline e2e_touchless_pipeline",
	ScriptName: "e2e_touchless_pipeline.star", EntrypointName: "pipeline_main_live",
}

// publishedEvent is one POST to the envelope destination: the envelope's
// fields and its payload, both as sent and decoded
type publishedEvent struct {
	envelope map[string]any
	payload  map[string]any
	event    SubjectEvent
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
		decision, err = publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject)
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
	want := SubjectEvent{
		SchemaVersion: SubjectEventSchemaVersion,
		MessageID:     event.MessageID,
		SentAt:        "2026-11-05T09:00:00.123456789Z",
		Sender:        testSender,
		Status:        SubjectStatusCompleted,
		Message:       testMessage,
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
		"s_document_kind":  SubjectEventKind,
		"s_document_id":    event.MessageID,
		"s_schema_version": SubjectEventSchemaVersion,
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
		_, err := publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject)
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
			decision, err := publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject)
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

// The id is a UUIDv5 in the namespace of the original run, and its name
// starts with a prefix that keeps it apart from the other ids a run derives
func TestSubjectEventIDIsDerivedFromTheOriginalRun(t *testing.T) {
	ids := map[string]string{}
	for _, runID := range []string{eventTestRunID, "0193a3c2-7d4e-7b3a-9c1f-5e6d7c8b9a02"} {
		client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse()}}
		_, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
			workflow.GetInfo(ctx).OriginalRunID = runID
			decision, err := publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject)
			ids[runID] = decision.MessageID
			return err
		})
		if err != nil {
			t.Fatalf("DecideFitness: %v", err)
		}
	}
	// UUIDv5 of eventTestRunID and "maestro/subject-event/" followed by the
	// JSON array of the send time, the message, the status, the policies and
	// the subject target
	if want := "c82513a7-b6d6-53c2-a175-81a1074c3ac6"; ids[eventTestRunID] != want {
		t.Errorf("message id = %q, want %q", ids[eventTestRunID], want)
	}
	if len(ids) != 2 {
		t.Errorf("message ids = %v, want one per original run", ids)
	}
	if first, second := ids[eventTestRunID], ids["0193a3c2-7d4e-7b3a-9c1f-5e6d7c8b9a02"]; first == second {
		t.Errorf("message ids = %q, %q; want one per original run", first, second)
	}
}

// An event has no id without the original run to derive it from, and the
// error says whether the run id did not parse or was the nil UUID
func TestSubjectEventRequiresAWorkflowRunUUID(t *testing.T) {
	for name, test := range map[string]struct{ runID, want string }{
		"not a UUID": {"not-a-uuid", "requires a workflow run UUID"},
		"nil UUID":   {"00000000-0000-0000-0000-000000000000", "requires a nonzero workflow run UUID"},
	} {
		t.Run(name, func(t *testing.T) {
			client := &fakeFilePoster{}
			published, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
				workflow.GetInfo(ctx).OriginalRunID = test.runID
				_, err := publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject)
				return err
			})
			if err == nil || !strings.Contains(err.Error(), test.want) || len(published) != 0 {
				t.Errorf("DecideFitness = %v with %d POSTs, want %q before any", err, len(published), test.want)
			}
		})
	}
}

// A destination that refuses the event leaves nothing to report as asked
func TestDecideFitnessFailsWhenTheEventIsNotPublished(t *testing.T) {
	client := &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: http.StatusBadRequest}}}
	decision := FitnessDecision{MessageID: "unset"}
	_, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
		var err error
		decision, err = publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "publish the subject event") {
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
				if first, err = publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject); err != nil {
					return err
				}
				second, err = publisher.DecideFitness(ctx, testSender, testMessage, test.policyID, test.policyVersion, test.subject)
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

// Two events about one subject at the same moment are different documents
// when the message or the status differs
func TestSubjectEventIDsDifferByMessageAndStatus(t *testing.T) {
	config := workflowConfig{Enabled: true, Config: validConfig()}
	for _, test := range []struct {
		name, message, status string
	}{
		{"message", "MNST finished", SubjectStatusCompleted},
		{"status", testMessage, "STARTED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse(), acceptedResponse()}}
			var first, second string
			_, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
				var err error
				if first, err = publisher.publishSubjectEvent(ctx, config, testSender, SubjectStatusCompleted, testMessage, nil, testDomainSubject); err != nil {
					return err
				}
				second, err = publisher.publishSubjectEvent(ctx, config, testSender, test.status, test.message, nil, testDomainSubject)
				return err
			})
			if err != nil {
				t.Fatalf("publishSubjectEvent: %v", err)
			}
			if first == "" || first == second {
				t.Errorf("message ids = %q, %q; want one per %s", first, second, test.name)
			}
		})
	}
}

// Every policy an event names and every identifier of its subject target is
// part of the id, not only the first of each, and the parts stay apart
// whatever characters they hold
func TestSubjectEventIDsCoverEveryPolicyAndIdentifier(t *testing.T) {
	config := workflowConfig{Enabled: true, Config: validConfig()}
	screen := FitnessPolicyRef{PolicyID: "domain.screen", PolicyVersion: "v1"}
	burn := FitnessPolicyRef{PolicyID: "domain.burn", PolicyVersion: "v1"}
	withIdentifiers := func(ids ...string) FitnessSubject {
		subject := testDomainSubject
		subject.Target.TargetIdentifiers = nil
		for _, id := range ids {
			subject.Target.TargetIdentifiers = append(subject.Target.TargetIdentifiers, v3.TargetIdentifier{TargetID: id, TargetIDType: v3.TargetIDTypeName})
		}
		return subject
	}
	type event struct {
		policies []FitnessPolicyRef
		subject  FitnessSubject
	}
	for _, test := range []struct {
		name          string
		first, second event
	}{
		{"a second policy", event{[]FitnessPolicyRef{screen}, testDomainSubject}, event{[]FitnessPolicyRef{screen, burn}, testDomainSubject}},
		{"the second policy", event{[]FitnessPolicyRef{screen, burn}, testDomainSubject}, event{[]FitnessPolicyRef{screen, {PolicyID: "domain.burn", PolicyVersion: "v2"}}, testDomainSubject}},
		// one policy whose version reads like a second policy is not two policies
		{"a version holding separators", event{[]FitnessPolicyRef{{PolicyID: "domain.screen", PolicyVersion: "v1/domain.burn@v1"}}, testDomainSubject}, event{[]FitnessPolicyRef{screen, burn}, testDomainSubject}},
		{"a second identifier", event{nil, withIdentifiers("domain-a")}, event{nil, withIdentifiers("domain-a", "alias-a")}},
		{"the second identifier", event{nil, withIdentifiers("domain-a", "alias-a")}, event{nil, withIdentifiers("domain-a", "alias-b")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse(), acceptedResponse()}}
			var first, second string
			published, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
				var err error
				if first, err = publisher.publishSubjectEvent(ctx, config, testSender, SubjectStatusCompleted, testMessage, test.first.policies, test.first.subject); err != nil {
					return err
				}
				second, err = publisher.publishSubjectEvent(ctx, config, testSender, SubjectStatusCompleted, testMessage, test.second.policies, test.second.subject)
				return err
			})
			if err != nil || len(published) != 2 {
				t.Fatalf("publishSubjectEvent = %v with %d POSTs, want two events", err, len(published))
			}
			if first == "" || first == second {
				t.Errorf("message ids = %q, %q; want one per %s", first, second, test.name)
			}
			if !reflect.DeepEqual(published[1].event.Policies, test.second.policies) || !reflect.DeepEqual(published[1].event.Subject, test.second.subject) {
				t.Errorf("event = %+v, want every policy and identifier it was given", published[1].event)
			}
		})
	}
}

// An event naming no policy only reports the status, so its payload has no
// fitness_policies key for a reader to act on
func TestSubjectEventNamingNoPolicyOmitsTheList(t *testing.T) {
	client := &fakeFilePoster{responses: []httpmodule.Response{acceptedResponse()}}
	published, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
		_, err := publisher.publishSubjectEvent(ctx, workflowConfig{Enabled: true, Config: validConfig()}, testSender, SubjectStatusCompleted, testMessage, nil, testDomainSubject)
		return err
	})
	if err != nil || len(published) != 1 {
		t.Fatalf("publishSubjectEvent = %v with %d POSTs, want one event", err, len(published))
	}
	payload := published[0].payload
	if _, present := payload["fitness_policies"]; present {
		t.Errorf("payload fitness_policies = %v, want the key omitted", payload["fitness_policies"])
	}
	if payload["status"] != SubjectStatusCompleted || payload["message"] != testMessage || payload["message_id"] == "" {
		t.Errorf("payload = %v, want the status, the message and a message id", payload)
	}
}

// A reader cannot tell who reports an event that lacks either sender name
func TestSubjectEventRequiresASender(t *testing.T) {
	for name, sender := range map[string]EventSender{
		"no t4": {T3: testSender.T3, ScriptName: testSender.ScriptName},
		"no t3": {T4: testSender.T4, T3: " ", ScriptName: testSender.ScriptName},
	} {
		t.Run(name, func(t *testing.T) {
			client := &fakeFilePoster{}
			published, err := eventTest(t, client, func(ctx workflow.Context, publisher *Publisher) error {
				_, err := publisher.DecideFitness(ctx, sender, testMessage, "domain.screen", "v1", testDomainSubject)
				return err
			})
			if err == nil || !strings.Contains(err.Error(), "requires the t4 and the t3") || len(published) != 0 {
				t.Errorf("DecideFitness = %v with %d POSTs, want a refusal before any", err, len(published))
			}
		})
	}
}

// The payload has exactly the fields of the example its reader is tested against
func TestSubjectEventMatchesTheReadersExample(t *testing.T) {
	data, err := os.ReadFile("testdata/subject_event.json")
	if err != nil {
		t.Fatal(err)
	}
	var example SubjectEvent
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
