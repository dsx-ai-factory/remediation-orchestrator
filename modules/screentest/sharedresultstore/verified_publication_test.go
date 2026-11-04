// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"net/http"
	"strings"
	"testing"

	"go.temporal.io/sdk/workflow"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestVerifiedPublicationCorrelatesSuccessReceipts(t *testing.T) {
	for _, publication := range []struct {
		name     string
		record   bool
		id       string
		response httpmodule.Response
	}{
		{"dispatch insert", false, "arbitrary-message-id", storedDispatchResponse()},
		{"dispatch duplicate", false, "arbitrary-message-id", duplicateDispatchResponse()},
		{"record insert", true, "arbitrary-record-id", storedRecordResponse()},
	} {
		t.Run(publication.name, func(t *testing.T) {
			for _, check := range []struct {
				name     string
				identity DocumentIdentity
				wantErr  bool
			}{
				{"exact document", DocumentIdentity{ID: publication.id, ContentHash: receiptContentHash}, false},
				{"different ID", DocumentIdentity{ID: "other-document", ContentHash: receiptContentHash}, true},
				{"different hash", DocumentIdentity{ID: publication.id, ContentHash: "sha256:" + strings.Repeat("f", 64)}, true},
			} {
				t.Run(check.name, func(t *testing.T) {
					client := &fakeFilePoster{responses: []httpmodule.Response{publication.response}}
					err := runVerifiedPublication(t, client, publication.record, check.identity)
					if (err != nil) != check.wantErr || len(client.calls) != 1 {
						t.Fatalf("publication error = %v, calls = %d; wantErr=%t, calls=1", err, len(client.calls), check.wantErr)
					}
					if check.wantErr {
						assertNonRetryable(t, err)
						if !strings.Contains(err.Error(), "response did not confirm storage") || strings.Contains(err.Error(), publication.id) || strings.Contains(err.Error(), receiptContentHash) {
							t.Fatalf("receipt mismatch error = %v, want generic confirmation failure", err)
						}
					}
				})
			}
		})
	}
}

func TestVerifiedRecordConfirmsOnlyMatchingStoredHash(t *testing.T) {
	identity := DocumentIdentity{ID: "arbitrary-record-id", ContentHash: receiptContentHash}
	for _, check := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{"already stored", `{"error":"record_id already exists","stored_content_hash":"` + receiptContentHash + `"}`, false},
		{"different content", `{"error":"private-conflict-detail","stored_content_hash":"sha256:` + strings.Repeat("f", 64) + `"}`, true},
		{"missing hash", `{"error":"private-conflict-detail"}`, true},
		{"wrong hash key case", `{"STORED_CONTENT_HASH":"` + receiptContentHash + `"}`, true},
		{"null hash", `{"stored_content_hash":null}`, true},
		{"numeric hash", `{"stored_content_hash":42}`, true},
		{"uppercase hash", `{"stored_content_hash":"sha256:` + strings.Repeat("A", 64) + `"}`, true},
		{"short hash", `{"stored_content_hash":"sha256:1234"}`, true},
		{"malformed JSON", `{private-conflict-detail`, true},
		{"trailing JSON", `{"stored_content_hash":"` + receiptContentHash + `"} {}`, true},
		{"array", `[{"stored_content_hash":"` + receiptContentHash + `"}]`, true},
		{"null body", `null`, true},
	} {
		t.Run(check.name, func(t *testing.T) {
			client := &fakeFilePoster{responses: []httpmodule.Response{{StatusCode: http.StatusConflict, Body: check.body}}}
			err := runVerifiedPublication(t, client, true, identity)
			if (err != nil) != check.wantErr || len(client.calls) != 1 {
				t.Fatalf("publication error = %v, calls = %d; wantErr=%t, calls=1", err, len(client.calls), check.wantErr)
			}
			if check.wantErr {
				assertNonRetryable(t, err)
				if strings.Contains(err.Error(), "private-conflict-detail") || strings.Contains(err.Error(), identity.ContentHash) {
					t.Fatalf("conflict error exposed response details: %v", err)
				}
			}
		})
	}
}

func TestMatchingConflictHashDoesNotChangeOtherPublicationPolicies(t *testing.T) {
	response := httpmodule.Response{StatusCode: http.StatusConflict, Body: `{"error":"conflict","stored_content_hash":"` + receiptContentHash + `"}`}
	t.Run("dispatch conflict", func(t *testing.T) {
		client := &fakeFilePoster{responses: []httpmodule.Response{response}}
		assertNonRetryable(t, runVerifiedPublication(t, client, false, DocumentIdentity{ID: "arbitrary-message-id", ContentHash: receiptContentHash}))
	})
	t.Run("unverified record conflict", func(t *testing.T) {
		client := &fakeFilePoster{responses: []httpmodule.Response{response}}
		env := publishTest(t, client, scriptrt.NewFile("record.json", "results", "record.json"))
		assertNonRetryable(t, env.GetWorkflowError())
	})
}

func TestVerifiedPublicationValidatesActivitySuppliedIdentity(t *testing.T) {
	for _, check := range []struct {
		name     string
		identity DocumentIdentity
	}{
		{"missing ID", DocumentIdentity{ContentHash: receiptContentHash}},
		{"oversized ID", DocumentIdentity{ID: strings.Repeat("a", 257), ContentHash: receiptContentHash}},
		{"NUL ID", DocumentIdentity{ID: "invalid\x00id", ContentHash: receiptContentHash}},
		{"missing hash", DocumentIdentity{ID: "document"}},
		{"invalid hash", DocumentIdentity{ID: "document", ContentHash: "sha256:" + strings.Repeat("F", 64)}},
	} {
		t.Run(check.name, func(t *testing.T) {
			client := &fakeFilePoster{}
			err := runVerifiedPublication(t, client, true, check.identity)
			assertNonRetryable(t, err)
			if len(client.calls) != 0 {
				t.Fatal("invalid document identity scheduled an HTTP request")
			}
		})
	}
	t.Run("receiver accepts opaque ID", func(t *testing.T) {
		response := storedRecordResponse()
		response.Body = strings.Replace(response.Body, "arbitrary-record-id", " ", 1)
		client := &fakeFilePoster{responses: []httpmodule.Response{response}}
		if err := runVerifiedPublication(t, client, true, DocumentIdentity{ID: " ", ContentHash: receiptContentHash}); err != nil {
			t.Fatal(err)
		}
	})
}

func runVerifiedPublication(t *testing.T, client *fakeFilePoster, record bool, identity DocumentIdentity) error {
	t.Helper()
	config := validConfig()
	publisher, env := newTestPublisher(t, &config, client)
	document := scriptrt.NewFile("document.json", "results", "document.json")
	if !record {
		return publisher.PublishVerifiedDispatchInActivity(t.Context(), config, `{}`, identity)
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return publisher.PublishVerifiedRecordTo(ctx, config, document, identity)
	})
	return env.GetWorkflowError()
}
