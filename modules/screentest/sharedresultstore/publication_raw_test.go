// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestRawPublicationUsesRecordedFormatAndPreservesBytes(t *testing.T) {
	for _, test := range []struct {
		name             string
		status, attempts int
		oversized        bool
	}{
		{name: "OK", status: 200, attempts: 1},
		{name: "created without envelope receipt", status: 201, attempts: 1},
		{name: "accepted", status: 202, attempts: 1},
		{name: "no content", status: 204, attempts: 1},
		{name: "envelope limit does not apply", status: 204, attempts: 1, oversized: true},
		{name: "rejected", status: 409, attempts: 1},
		{name: "retry same format and destination", status: 503, attempts: 3},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := validConfig()
			client := &fakeFilePoster{readFileBodies: true, responses: []httpmodule.Response{{StatusCode: test.status}}}
			publisher, env := newTestPublisher(t, &config, client)
			recorded := resolveTestConfig(t, config)
			recorded.Format = "raw"
			recorded.BaseURL = "https://raw.example.com/posting"
			env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: recorded}).Once()
			body := "{\n  \"custom.key\": 1.00, \"label\": \"原文<&>\"\n}\n"
			if test.oversized {
				body = `{"value":"` + strings.Repeat("x", maxPublicationEnvelopeBytes) + `"}`
			}
			source := &observedFileSource{body: body}
			registry := scriptrt.NewFileSourceRegistry()
			registry.Register("original", source)
			env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return publisher.PublishRecord(ctx, scriptrt.NewFile("record.json", "original", "record"))
			})
			if err := env.GetWorkflowError(); (err != nil) != (test.status >= 300) {
				t.Fatalf("publication error=%v, status=%d", err, test.status)
			}
			if len(client.calls) != test.attempts || len(client.bodies) != test.attempts || source.opens.Load() != int32(test.attempts) || source.closes.Load() != int32(test.attempts) {
				t.Fatalf("calls=%d bodies=%d opens=%d closes=%d want=%d", len(client.calls), len(client.bodies), source.opens.Load(), source.closes.Load(), test.attempts)
			}
			for i, call := range client.calls {
				if call.endpoint != recorded.BaseURL || call.auth != recorded.AuthProfile || call.contentType != "application/json" {
					t.Fatalf("raw publication changed destination or authentication: %+v", call)
				}
				if client.bodies[i] != body {
					t.Fatalf("raw publication changed the original bytes: sent=%d original=%d", len(client.bodies[i]), len(body))
				}
			}
			env.AssertExpectations(t)
		})
	}
}

func TestPublishVerifiedDispatchInActivity_Raw(t *testing.T) {
	const contract = "{\n  \"message_id\": \"dispatch-1\", \"custom.key\": 1.00\n}\n"
	config := validConfig()
	config.Format = "raw"
	client := &fakeFilePoster{readFileBodies: true, responses: []httpmodule.Response{{StatusCode: http.StatusNoContent}}}
	publisher, _ := newTestPublisher(t, &config, client)
	err := publisher.PublishVerifiedDispatchInActivity(t.Context(), resolveTestConfig(t, config), contract, DocumentIdentity{ID: "dispatch-1", ContentHash: receiptContentHash})
	if err != nil {
		t.Fatalf("publish raw dispatch through the original registry: %v", err)
	}
	if len(client.bodies) != 1 || client.bodies[0] != contract {
		t.Fatalf("raw dispatch did not preserve the original contract: bodies=%v", client.bodies)
	}
}

func TestUnknownRecordedPublicationFormatFailsWithoutHTTP(t *testing.T) {
	config := validConfig()
	client := &fakeFilePoster{}
	publisher, env := newTestPublisher(t, &config, client)
	recorded := resolveTestConfig(t, config)
	recorded.Format = "unsupported"
	env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: recorded}).Once()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return publisher.PublishRecord(ctx, scriptrt.NewFile("record.json", "original", "record"))
	})
	err := env.GetWorkflowError()
	assertNonRetryable(t, err)
	if !strings.Contains(fmt.Sprint(err), "publication format") || len(client.calls) != 0 {
		t.Fatalf("unknown format error=%v calls=%d", err, len(client.calls))
	}
	env.AssertExpectations(t)
}

func TestRecordedEnvelopeFormatSurvivesRawDefault(t *testing.T) {
	live := validConfig()
	live.Format = ""
	client := &fakeFilePoster{readFileBodies: true, responses: []httpmodule.Response{{StatusCode: http.StatusCreated, Body: `{"status":"Created"}`}}}
	publisher, env := newTestPublisher(t, &live, client)
	env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: resolveTestConfig(t, validConfig())}).Once()
	const body = `{"record_id":"record-1","correlation_id":"run-1","schema_version":"3.0.0"}`
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("original", &observedFileSource{body: body})
	env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return publisher.PublishRecord(ctx, scriptrt.NewFile("record.json", "original", "record"))
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("publish using a recorded envelope configuration: %v", err)
	}
	if len(client.bodies) != 1 {
		t.Fatalf("POSTs=%d, want one envelope", len(client.bodies))
	}
	var envelope publicationEnvelope
	if err := json.Unmarshal([]byte(client.bodies[0]), &envelope); err != nil || envelope.Payload != body || envelope.Kind != "result" {
		t.Fatalf("recorded envelope configuration inherited the live raw default: body=%s error=%v", client.bodies[0], err)
	}
	env.AssertExpectations(t)
}

func TestMissingPublicationFormatDefaultsToRecordedRaw(t *testing.T) {
	config := validConfig()
	config.Format = ""
	client := &fakeFilePoster{readFileBodies: true, responses: []httpmodule.Response{{StatusCode: http.StatusNoContent}}}
	publisher, env := newTestPublisher(t, &config, client)
	const body = `{"record_id":"record-1","custom.key":1.00}`
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("original", &observedFileSource{body: body})
	env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		recorded, err := publisher.ConfigForExecution(ctx)
		if err != nil {
			return err
		}
		if recorded == nil || recorded.Format != "raw" {
			return fmt.Errorf("default format was not explicitly recorded as raw: %+v", recorded)
		}
		return publisher.PublishVerifiedRecordTo(ctx, *recorded, scriptrt.NewFile("record.json", "original", "record"), DocumentIdentity{ID: "record-1", ContentHash: receiptContentHash})
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if len(client.bodies) != 1 || client.bodies[0] != body {
		t.Fatalf("default publication did not preserve raw JSON: bodies=%v", client.bodies)
	}
}

func TestRecordedMissingFormatUsesRawDefault(t *testing.T) {
	config := validConfig()
	client := &fakeFilePoster{readFileBodies: true, responses: []httpmodule.Response{{StatusCode: http.StatusNoContent}}}
	publisher, env := newTestPublisher(t, &config, client)
	recorded := resolveTestConfig(t, config)
	recorded.Format = ""
	env.OnSideEffect().Return(workflowConfig{Enabled: true, Config: recorded}).Once()
	const body = `{"custom.key":1.00}`
	registry := scriptrt.NewFileSourceRegistry()
	registry.Register("original", &observedFileSource{body: body})
	env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: scriptrt.WithFileSourceRegistry(t.Context(), registry)})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return publisher.PublishRecord(ctx, scriptrt.NewFile("record.json", "original", "record"))
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if len(client.bodies) != 1 || client.bodies[0] != body {
		t.Fatalf("missing recorded format inherited the live envelope configuration: bodies=%v", client.bodies)
	}
	env.AssertExpectations(t)
}
