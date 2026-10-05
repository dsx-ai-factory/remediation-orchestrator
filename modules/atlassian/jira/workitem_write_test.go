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
	"context"
	"testing"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/messaging"
)

func TestCommentSyncRendersServerImagesInline(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(context.Context, mediaIDArgs) (*mediaIDResult, error) {
		return nil, nil // Jira Server has no media UUIDs.
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityMediaID})
	env.RegisterActivityWithOptions(func(context.Context, workItemAttachArgs) (*workItemAttachResult, error) {
		return &workItemAttachResult{Content: "https://jira.example.com/attachment/123", MimeType: "image/png"}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemAttach})
	var rendered []string
	env.RegisterActivityWithOptions(func(_ context.Context, args workItemCommentAddArgs) (*workItemCommentAddResult, error) {
		comment, err := atlassian.CoerceViaJSONTo[*models.IssueCommentScheme](args.Comment)
		if err != nil {
			return nil, err
		}
		body, err := atlassian.CoerceViaJSONTo[map[string]any](comment.Body)
		if err != nil {
			return nil, err
		}
		wiki, err := atlassian.ADFToWikiMarkup(body)
		if err != nil {
			return nil, err
		}
		rendered = append(rendered, wiki)
		return &workItemCommentAddResult{}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemCommentAdd})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		cfg := &config{
			WorkItem: &WorkItem{Key: "DST-1", ID: "1", ConnectionName: "destination"},
			FieldsMetadata: map[string]*atlassian.WorkItemFieldMetadata{
				"comment": {
					Key: "comment", Name: "Comment",
					Schema:     &models.IssueFieldSchemaScheme{System: "comment", Type: "comments-page"},
					Operations: []string{"add"},
				},
			},
			FieldValues: map[string]any{"comment": &atlassian.WorkItemCommentPageScheme{}},
		}
		var revisions []*messaging.Revision
		// Repeated references must retain the image hint when the media lookup is cached.
		for range 2 {
			revisions = append(revisions, messaging.Comment(
				messaging.SetContent(FormatADF, &models.CommentNodeScheme{Type: "doc", Version: 1, Content: []*models.CommentNodeScheme{
					{Type: "mediaSingle", Content: []*models.CommentNodeScheme{
						{Type: "media", Attrs: map[string]any{"type": "file", "id": "source-media", "collection": ""}},
					}},
				}}),
				messaging.SetHeader(MetadataKeyMediaIDMapping, map[string]*scriptrt.File{
					"source-media": {Name: "image.png", FileSource: "jira:source", FileSourceInternalID: "123"},
				}),
			))
		}
		_, err := processRevisions(ctx, cfg, revisions)
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if len(rendered) != 2 {
		t.Fatalf("rendered %d comments, want 2", len(rendered))
	}
	for _, wiki := range rendered {
		if want := "!https://jira.example.com/attachment/123!"; wiki != want {
			t.Errorf("rendered comment = %q, want %q", wiki, want)
		}
	}
}

// TestShouldSkipCommentRevision pins the write-side filter matrix. The two
// claim axes (JSDPublic, Visibility) and the private_comments override are
// the only inputs; failure modes for a stray axis (e.g. on-prem reads
// emitting a synthetic jsd_public=false) silently dropped on-prem comments
// during sync until the read side stopped synthesizing the header.
func TestShouldSkipCommentRevision(t *testing.T) {
	roleVis, err := NewCommentVisibility(CommentVisibilityTypeRole, "Developers")
	if err != nil {
		t.Fatalf("NewCommentVisibility: %v", err)
	}

	tests := []struct {
		name            string
		opts            []messaging.Option
		privateComments bool
		publicRoles     []string
		wantSkip        bool
	}{
		{
			name: "no claim headers, plain comment writes through",
		},
		{
			name: "jsd_public=true writes through",
			opts: []messaging.Option{messaging.SetHeader(MetadataKeyJSDPublic, true)},
		},
		{
			name:     "jsd_public=false skipped without private_comments",
			opts:     []messaging.Option{messaging.SetHeader(MetadataKeyJSDPublic, false)},
			wantSkip: true,
		},
		{
			name:            "jsd_public=false written when private_comments=true",
			opts:            []messaging.Option{messaging.SetHeader(MetadataKeyJSDPublic, false)},
			privateComments: true,
		},
		{
			name:     "role-restricted skipped when role not in public_roles",
			opts:     []messaging.Option{messaging.SetHeader(MetadataKeyCommentVisibility, roleVis)},
			wantSkip: true,
		},
		{
			name:        "role-restricted written when role in public_roles",
			opts:        []messaging.Option{messaging.SetHeader(MetadataKeyCommentVisibility, roleVis)},
			publicRoles: []string{"Developers"},
		},
		{
			name:        "role-restricted skipped when public_roles names a different role",
			opts:        []messaging.Option{messaging.SetHeader(MetadataKeyCommentVisibility, roleVis)},
			publicRoles: []string{"Administrators"},
			wantSkip:    true,
		},
		{
			name:            "role-restricted written when private_comments=true ignores public_roles",
			opts:            []messaging.Option{messaging.SetHeader(MetadataKeyCommentVisibility, roleVis)},
			privateComments: true,
		},
		{
			name: "jsd_public=false plus role-restricted skipped on either axis",
			opts: []messaging.Option{
				messaging.SetHeader(MetadataKeyJSDPublic, false),
				messaging.SetHeader(MetadataKeyCommentVisibility, roleVis),
			},
			publicRoles: []string{"Developers"},
			wantSkip:    true,
		},
		{
			name: "typed-nil visibility passes the filter as a clear-visibility request",
			opts: []messaging.Option{messaging.SetHeader(MetadataKeyCommentVisibility, (*CommentVisibility)(nil))},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rev := messaging.Comment(tt.opts...)
			if got := shouldSkipCommentRevision(rev, tt.privateComments, tt.publicRoles); got != tt.wantSkip {
				t.Fatalf("shouldSkipCommentRevision = %v, want %v", got, tt.wantSkip)
			}
		})
	}
}
