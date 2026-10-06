// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/messaging"
)

func init() {
	scriptrt.RegisterDurableValueType[any]()
}

func loadTestData(t *testing.T, filename string, out any) error {
	t.Helper()
	// Load a file from testdata
	data, err := os.ReadFile(filepath.Join("testdata", filename))
	if err != nil {
		t.Fatalf("failed to read test data: %v", err)
	}
	return json.Unmarshal(data, out)
}

func TestAddRevision(t *testing.T) {
	type args struct {
		Meta         *atlassian.WorkItemFieldMetadata
		CanMerge     bool
		CurrentValue any
		Rev          *messaging.Revision
	}

	var allArgs []args
	if err := loadTestData(t, "addrevision_have.json", &allArgs); err != nil {
		t.Fatal(err)
	}
	updates := new(workItemUpdates)
	for _, a := range allArgs {
		updates.AddRevision(a.Meta, a.CanMerge, a.CurrentValue, a.Rev)
	}
	var want map[string]any
	if err := loadTestData(t, "addrevision_want.json", &want); err != nil {
		t.Fatal(err)
	}
	got, err := atlassian.CoerceViaJSONTo[map[string]any](updates)
	if err != nil {
		t.Fatal(err)
	}

	var mapeq func(a, b map[string]any) bool
	mapeq = func(a, b map[string]any) bool {
		if len(a) != len(b) {
			return false
		}
		for k, v := range a {
			vb, ok := b[k]
			if !ok {
				return false
			}
			switch vt := v.(type) {
			case map[string]any:
				return mapeq(vt, vb.(map[string]any))
			case string, int, bool, float64:
				return v == vb
			}
		}
		return true
	}
	if !mapeq(got, want) {
		t.Errorf("got: %#v !=\nwant %#v", got, want)
	}
}

func TestAddRevisionRemoteLinkUsesRemoteLinkCollection(t *testing.T) {
	updates := new(workItemUpdates)
	meta := &atlassian.WorkItemFieldMetadata{
		Name: "RemoteWorkItemLink",
		Key:  "RemoteWorkItemLink",
		Schema: &models.IssueFieldSchemaScheme{
			Type:   "*RemoteWorkItemLink",
			System: "RemoteWorkItemLink",
		},
		Operations: []string{"add", "remove", "set"},
	}

	err := updates.AddRevision(meta, true, nil, RemoteLink(
		"https://jira.example.com/browse/DEMO-123",
		"DEMO-123",
		"ticket_sync:SRC-1:DEMO-123",
		"",
		"",
		nil,
	))
	if err != nil {
		t.Fatalf("AddRevision returned error: %v", err)
	}

	if len(updates.RemoteLinks) != 1 {
		t.Fatalf("remote links = %d, want 1", len(updates.RemoteLinks))
	}
	if updates.RemoteLinks[0].GlobalID != "ticket_sync:SRC-1:DEMO-123" {
		t.Errorf("globalID = %q, want ticket_sync:SRC-1:DEMO-123", updates.RemoteLinks[0].GlobalID)
	}
	if updates.RemoteLinks[0].Object == nil {
		t.Fatalf("remote link object = nil")
	}
	if updates.RemoteLinks[0].Object.URL != "https://jira.example.com/browse/DEMO-123" {
		t.Errorf("url = %q", updates.RemoteLinks[0].Object.URL)
	}
	if updates.Fields != nil || len(updates.Operations) != 0 {
		t.Fatalf("remote link was routed through issue edit payload: fields=%#v operations=%#v", updates.Fields, updates.Operations)
	}
}

func TestAddRevisionCommentVisibility(t *testing.T) {
	meta := &atlassian.WorkItemFieldMetadata{
		Key:        "comment",
		Operations: []string{"add"},
		Schema: &models.IssueFieldSchemaScheme{
			Type:   "comments-page",
			System: "comment",
		},
	}
	headers, err := NewCommentVisibility("group", "dcops")
	if err != nil {
		t.Fatal(err)
	}

	updates := new(workItemUpdates)
	err = updates.AddRevision(meta, true, nil, messaging.Comment(
		messaging.SetContent(messaging.FormatText, "provider-visible"),
		messaging.SetHeader(MetadataKeyCommentVisibility, headers),
	))
	if err != nil {
		t.Fatal(err)
	}

	ops := updates.Operations["comment"]
	if len(ops) != 1 {
		t.Fatalf("expected one comment operation, got %d", len(ops))
	}
	comment, ok := ops[0]["add"].(*models.IssueCommentScheme)
	if !ok {
		t.Fatalf("expected IssueCommentScheme, got %T", ops[0]["add"])
	}
	if comment.Visibility == nil {
		t.Fatal("expected comment visibility")
	}
	if comment.Visibility.Type != "group" || comment.Visibility.Value != "dcops" {
		t.Fatalf("unexpected visibility: %#v", comment.Visibility)
	}
}

func TestAddRevisionCommentVisibilityOverridesNativeComment(t *testing.T) {
	meta := &atlassian.WorkItemFieldMetadata{
		Key:        "comment",
		Operations: []string{"add"},
		Schema: &models.IssueFieldSchemaScheme{
			Type:   "comments-page",
			System: "comment",
		},
	}
	headers, err := NewCommentVisibility("role", "Developers")
	if err != nil {
		t.Fatal(err)
	}

	updates := new(workItemUpdates)
	err = updates.AddRevision(meta, true, nil, messaging.Comment(
		messaging.SetContent(FormatComment, &models.IssueCommentScheme{
			Body: &models.CommentNodeScheme{
				Type:    "doc",
				Version: 1,
				Content: []*models.CommentNodeScheme{{
					Type: "paragraph",
					Content: []*models.CommentNodeScheme{{
						Type: "text",
						Text: "native comment",
					}},
				}},
			},
			Visibility: &models.CommentVisibilityScheme{
				Type:  "group",
				Value: "old-group",
			},
		}),
		messaging.SetHeader(MetadataKeyCommentVisibility, headers),
	))
	if err != nil {
		t.Fatal(err)
	}

	ops := updates.Operations["comment"]
	if len(ops) != 1 {
		t.Fatalf("expected one comment operation, got %d", len(ops))
	}
	comment, ok := ops[0]["add"].(*models.IssueCommentScheme)
	if !ok {
		t.Fatalf("expected IssueCommentScheme, got %T", ops[0]["add"])
	}
	if comment.Visibility == nil {
		t.Fatal("expected comment visibility")
	}
	if comment.Visibility.Type != "role" || comment.Visibility.Value != "Developers" {
		t.Fatalf("unexpected visibility: %#v", comment.Visibility)
	}
}

// TestAddRevisionCommentVisibilityClear pins that jira.comment_visibility(None)
// produces a write payload that emits "visibility": null. The upstream
// IssueCommentScheme.Visibility field carries json:",omitempty" which would
// drop a typed-nil pointer; the writeCommentSchemeWithClear wrapper bypasses
// that so Jira sees an explicit null and clears the existing restriction on
// edit.
func TestAddRevisionCommentVisibilityClear(t *testing.T) {
	meta := &atlassian.WorkItemFieldMetadata{
		Key:        "comment",
		Operations: []string{"add"},
		Schema: &models.IssueFieldSchemaScheme{
			Type:   "comments-page",
			System: "comment",
		},
	}

	updates := new(workItemUpdates)
	err := updates.AddRevision(meta, true, nil, messaging.Comment(
		messaging.SetContent(messaging.FormatText, "clear-vis comment"),
		messaging.SetHeader(MetadataKeyCommentVisibility, (*CommentVisibility)(nil)),
	))
	if err != nil {
		t.Fatal(err)
	}

	ops := updates.Operations["comment"]
	if len(ops) != 1 {
		t.Fatalf("expected one comment operation, got %d", len(ops))
	}
	wrapper, ok := ops[0]["add"].(*writeCommentSchemeWithClear)
	if !ok {
		t.Fatalf("expected *writeCommentSchemeWithClear for clear-visibility intent, got %T", ops[0]["add"])
	}
	out, err := json.Marshal(wrapper)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	v, present := decoded["visibility"]
	if !present {
		t.Fatalf("expected visibility key present, got %s", out)
	}
	if v != nil {
		t.Fatalf("expected visibility null, got %v (%s)", v, out)
	}
}

// TestAddRevisionCommentVisibilityAbsent pins that an unset visibility header
// emits no visibility key at all so an edit leaves the existing restriction
// untouched.
func TestAddRevisionCommentVisibilityAbsent(t *testing.T) {
	meta := &atlassian.WorkItemFieldMetadata{
		Key:        "comment",
		Operations: []string{"add"},
		Schema: &models.IssueFieldSchemaScheme{
			Type:   "comments-page",
			System: "comment",
		},
	}

	updates := new(workItemUpdates)
	err := updates.AddRevision(meta, true, nil, messaging.Comment(
		messaging.SetContent(messaging.FormatText, "no-vis-claim comment"),
	))
	if err != nil {
		t.Fatal(err)
	}

	ops := updates.Operations["comment"]
	if len(ops) != 1 {
		t.Fatalf("expected one comment operation, got %d", len(ops))
	}
	comment, ok := ops[0]["add"].(*models.IssueCommentScheme)
	if !ok {
		t.Fatalf("expected *IssueCommentScheme for no-claim path, got %T", ops[0]["add"])
	}
	out, err := json.Marshal(comment)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, present := decoded["visibility"]; present {
		t.Fatalf("expected visibility key absent, got %s", out)
	}
}

// TestAddRevisionCommentProperties pins that a jira.comment_properties
// header on the revision flows through to the outbound IssueCommentScheme.
// The patched upstream type already has Properties, so the property array
// goes directly on the comment without any wrapper.
func TestAddRevisionCommentProperties(t *testing.T) {
	meta := &atlassian.WorkItemFieldMetadata{
		Key:        "comment",
		Operations: []string{"add"},
		Schema: &models.IssueFieldSchemaScheme{
			Type:   "comments-page",
			System: "comment",
		},
	}

	updates := new(workItemUpdates)
	err := updates.AddRevision(meta, true, nil, messaging.Comment(
		messaging.SetContent(messaging.FormatText, "tagged comment"),
		messaging.SetHeader(MetadataKeyCommentProperties, map[string]any{
			"maestro.sync.source": map[string]any{"url": "https://jira.example.com/comment/9"},
		}),
	))
	if err != nil {
		t.Fatal(err)
	}

	ops := updates.Operations["comment"]
	if len(ops) != 1 {
		t.Fatalf("expected one comment operation, got %d", len(ops))
	}
	comment, ok := commentSchemeFromOp(ops[0]["add"])
	if !ok {
		t.Fatalf("expected commentSchemeFromOp to unwrap, got %T", ops[0]["add"])
	}
	if len(comment.Properties) != 1 {
		t.Fatalf("expected one property, got %d", len(comment.Properties))
	}
	if comment.Properties[0].Key != "maestro.sync.source" {
		t.Fatalf("property key = %q, want maestro.sync.source", comment.Properties[0].Key)
	}
}

func TestNewCommentVisibility(t *testing.T) {
	tests := []struct {
		name    string
		type_   string
		value   string
		wantErr bool
	}{
		{name: "role ok", type_: "role", value: "Developers"},
		{name: "group ok", type_: "group", value: "dcops"},
		{name: "empty type", type_: "", value: "Developers", wantErr: true},
		{name: "unknown type", type_: "anonymous", value: "Developers", wantErr: true},
		{name: "empty value", type_: "role", value: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := NewCommentVisibility(tt.type_, tt.value)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error for type=%q value=%q", tt.type_, tt.value)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if v.Type != tt.type_ || v.Value != tt.value {
				t.Fatalf("got %#v, want type=%q value=%q", v, tt.type_, tt.value)
			}
		})
	}
}

// TestCommentVisibilityNilReceiverAttrs pins that Attrs on a typed-nil
// receiver returns an empty StarDict instead of panicking. The repro is
// a Starlark caller invoking jira.comment_visibility(None) — the runtime
// exposes the typed-nil via toStarValue, which calls Attrs to build the
// Starlark struct.
func TestCommentVisibilityNilReceiverAttrs(t *testing.T) {
	var v *CommentVisibility
	dict := v.Attrs()
	if dict == nil {
		t.Fatalf("Attrs returned nil dict")
	}
	if _, ok := dict["type"]; !ok {
		t.Fatalf("Attrs missing type key on nil receiver: %v", dict)
	}
	if _, ok := dict["value"]; !ok {
		t.Fatalf("Attrs missing value key on nil receiver: %v", dict)
	}
}
