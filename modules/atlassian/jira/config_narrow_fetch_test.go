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
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/messaging"
)

// fieldMapActivity mocks the issue fetch. It returns the identity fields and
// the recognized field IDs, plus edit metadata for a field it never returns,
// as Jira may report metadata for fields whose values weren't fetched.
func fieldMapActivity(recognized []string, fetches *[][]string) func(context.Context, workItemGetArgs) (*workItemGetResult, error) {
	return func(_ context.Context, args workItemGetArgs) (*workItemGetResult, error) {
		*fetches = append(*fetches, args.Fields)
		fields := map[string]any{"created": "2026-01-01T00:00:00.000+0000", "updated": "2026-01-01T00:00:00.000+0000"}
		names := make(map[string]string)
		for _, id := range recognized {
			fields[id] = "value"
			names[id] = strings.ToUpper(id[:1]) + id[1:]
		}
		return &workItemGetResult{FieldMap: &atlassian.WorkItemScheme{
			ID: "1", Key: "SRC-1",
			EditMeta: &atlassian.WorkItemEditMeta{Fields: map[string]*atlassian.WorkItemFieldMetadata{
				"customfield_1": {Key: "customfield_1", Name: "Customer Request Type"},
			}},
			Fields: fields,
			Names:  names,
		}}, nil
	}
}

func TestIssueFetchFields(t *testing.T) {
	allWithoutComments := []string{"*all", "attachment", "created", "updated", "project", "issuetype", "-comment"}
	base := []string{"created", "updated", "project", "issuetype"}
	tests := []struct {
		name string
		read []string
		// write, when set, runs Write with these revisions instead of a read.
		write []*messaging.Revision
		// recognized lists the field IDs Jira returns on a narrow fetch.
		recognized []string
		// versions overrides GetVersion results, to replay recorded histories.
		versions    map[string]workflow.Version
		wantFetches [][]string
	}{
		{name: "read without a field list fetches status and summary", recognized: []string{"status", "summary"}, wantFetches: [][]string{append(slices.Clone(base), "status", "summary")}},
		{name: "read excluding a default field keeps the rest of the default", read: []string{"-summary"}, recognized: []string{"status", "summary"}, wantFetches: [][]string{append(slices.Clone(base), "status", "summary")}},
		{name: "read of comments fetches comments and attachments", read: []string{"comment"}, wantFetches: [][]string{append(slices.Clone(base), "comment", "attachment")}},
		{
			name:        "read of comments without inline comments still fetches attachments",
			read:        []string{"comment"},
			versions:    map[string]workflow.Version{"jira-read-inline-comments": workflow.DefaultVersion},
			wantFetches: [][]string{append(slices.Clone(base), "attachment")},
		},
		{name: "read excluding all fields fetches only identity fields", read: []string{"-*all"}, wantFetches: [][]string{base}},
		{name: "read of a field by ID fetches that field", read: []string{"status"}, recognized: []string{"status"}, wantFetches: [][]string{append(slices.Clone(base), "status")}},
		{
			name: "read of a field by display name falls back to all fields",
			read: []string{"Customer Request Type"},
			wantFetches: [][]string{
				append(slices.Clone(base), "Customer Request Type"),
				allWithoutComments,
			},
		},
		{
			name:        "recorded history reads all fields",
			read:        []string{"comment"},
			versions:    map[string]workflow.Version{"jira-narrow-issue-fetch": workflow.DefaultVersion},
			wantFetches: [][]string{{"*all", "attachment", "created", "updated", "project", "issuetype"}},
		},
		{name: "property write fetches only identity fields", write: []*messaging.Revision{Property("sync.floor", map[string]any{"ts": "x"})}, wantFetches: [][]string{base}},
		{name: "comment add fetches no comments", write: []*messaging.Revision{messaging.Comment(messaging.SetContent(messaging.FormatText, "hello"))}, wantFetches: [][]string{base}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			for id, v := range tt.versions {
				env.OnGetVersion(id, workflow.DefaultVersion, 1).Return(v)
			}
			var fetches [][]string
			env.RegisterActivityWithOptions(fieldMapActivity(tt.recognized, &fetches),
				activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemFieldMap})
			env.RegisterActivityWithOptions(func(context.Context, workItemSetPropertyArgs) (*workItemSetpropertyResult, error) {
				return &workItemSetpropertyResult{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemSetProperty})
			env.RegisterActivityWithOptions(func(context.Context, workItemCommentAddArgs) (*workItemCommentAddResult, error) {
				return &workItemCommentAddResult{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemCommentAdd})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				wi := &WorkItem{ID: "1", Key: "SRC-1", ConnectionName: "source"}
				if tt.write != nil {
					return wi.Write(ctx, tt.write, WithFieldParticipation([]string{"*all"}), WithPropertyParticipation([]string{"*all"}))
				}
				_, err := newConfigFromWorkItem(ctx, wi, WithFieldParticipation(tt.read))
				return err
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if !slices.EqualFunc(fetches, tt.wantFetches, slices.Equal[[]string]) {
				t.Errorf("fetched fields %v, want %v", fetches, tt.wantFetches)
			}
		})
	}
}

func TestUnresolvedFieldsSkipsPseudoFields(t *testing.T) {
	item := &atlassian.WorkItemScheme{Fields: map[string]any{}}
	requested := []string{"comment", "RemoteWorkItemLink", "link", "remoteissuelink"}
	if got := unresolvedFields(requested, item); len(got) != 0 {
		t.Errorf("unresolvedFields(%v) = %v, want none", requested, got)
	}
}

func TestRecordedHistoriesKeepFullFetches(t *testing.T) {
	for _, v := range []workflow.Version{workflow.DefaultVersion, 1} {
		recorded := v == workflow.DefaultVersion
		t.Run(fmt.Sprintf("version %d", v), func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.OnGetVersion("jira-narrow-issue-fetch", workflow.DefaultVersion, 1).Return(v)
			env.OnGetVersion("jira-transform-skip-fetch", workflow.DefaultVersion, 1).Return(v)
			var fetches [][]string
			env.RegisterActivityWithOptions(fieldMapActivity(nil, &fetches),
				activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemFieldMap})
			var readFields []string
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				readFields = starlarkReadFields(ctx, nil)
				_, err := transformWorkItem(ctx, &WorkItem{ID: "1", Key: "SRC-1", ConnectionName: "source"}, "")
				return err
			})
			if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "not yet implemented") {
				t.Fatalf("transformWorkItem error = %v, want not yet implemented", err)
			}
			wantRead := []string(nil)
			wantFetches := 0
			if recorded {
				wantRead = []string{"*all"}
				wantFetches = 1
			}
			if !slices.Equal(readFields, wantRead) {
				t.Errorf("omitted Starlark fields = %v, want %v", readFields, wantRead)
			}
			if len(fetches) != wantFetches {
				t.Errorf("transformWorkItem fetched %d times, want %d", len(fetches), wantFetches)
			}
		})
	}
}

func TestWriteEditsExistingCommentByItemHint(t *testing.T) {
	const self = "https://jira.example.com/rest/api/3/issue/1/comment/42"
	tests := []struct {
		name       string
		version    workflow.Version
		wantEdited []string
		wantAdded  int
	}{
		{name: "edits the comment", version: 1, wantEdited: []string{"42"}},
		// Recorded histories added edits as new comments; replay must too.
		{name: "recorded history adds a new comment", version: workflow.DefaultVersion, wantAdded: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.OnGetVersion("jira-narrow-issue-fetch", workflow.DefaultVersion, 1).Return(tt.version)
			env.RegisterActivityWithOptions(func(context.Context, workItemGetArgs) (*workItemGetResult, error) {
				return &workItemGetResult{FieldMap: &atlassian.WorkItemScheme{
					ID: "1", Key: "SRC-1",
					EditMeta: &atlassian.WorkItemEditMeta{Fields: map[string]*atlassian.WorkItemFieldMetadata{}},
					Fields:   map[string]any{"created": "2026-01-01T00:00:00.000+0000", "updated": "2026-01-01T00:00:00.000+0000"},
				}}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemFieldMap})
			env.RegisterActivityWithOptions(func(context.Context, workItemCommentPageArgs) (*workItemCommentPageResult, error) {
				page := &atlassian.WorkItemCommentPageScheme{Comments: []*atlassian.WorkItemCommentScheme{
					{IssueCommentScheme: models.IssueCommentScheme{ID: "42", Self: self}},
				}}
				page.Total = 1
				return &workItemCommentPageResult{Page: page}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemCommentPage})
			var edited []string
			env.RegisterActivityWithOptions(func(_ context.Context, args workItemCommentEditArgs) (*workItemCommentEditResult, error) {
				edited = append(edited, args.CommentID)
				return &workItemCommentEditResult{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemCommentEdit})
			added := 0
			env.RegisterActivityWithOptions(func(context.Context, workItemCommentAddArgs) (*workItemCommentAddResult, error) {
				added++
				return &workItemCommentAddResult{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemCommentAdd})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				wi := &WorkItem{ID: "1", Key: "SRC-1", ConnectionName: "source"}
				return wi.Write(ctx, []*messaging.Revision{messaging.Comment(
					messaging.SetContent(messaging.FormatText, "edited"),
					messaging.SetHeader(MetadataKeyItemHint, self),
				)})
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(edited, tt.wantEdited) || added != tt.wantAdded {
				t.Errorf("edited %v and added %d comments, want %v edited and %d added", edited, added, tt.wantEdited, tt.wantAdded)
			}
		})
	}
}
