// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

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
		decision, err = publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject)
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
		_, err := publisher.DecideFitness(ctx, testSender, testMessage, "domain.screen", "v1", testDomainSubject)
		return err
	})
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "require the HTTP module") {
		t.Errorf("DecideFitness without the HTTP module = %v, want a refusal naming it", err)
	}
}
