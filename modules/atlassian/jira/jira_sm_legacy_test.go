// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/messaging"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestFieldsToRevisions(t *testing.T) {
	tests := []struct {
		name     string
		summary  string
		fields   map[string]any
		wantLen  int
		checkKey func(t *testing.T, revisions []*messaging.Revision)
	}{
		{
			name:    "summary only",
			summary: "Test Summary",
			fields:  map[string]any{},
			wantLen: 1,
			checkKey: func(t *testing.T, revisions []*messaging.Revision) {
				if key, ok := revisions[0].Key(); !ok || key != "summary" {
					t.Errorf("expected key 'summary', got %q", key)
				}
				if val, ok := revisions[0].Content(messaging.FormatText); !ok || val != "Test Summary" {
					t.Errorf("expected value 'Test Summary', got %v", val)
				}
			},
		},
		{
			name:    "summary and fields",
			summary: "Test Summary",
			fields: map[string]any{
				"Asset Name":     "asset-0001",
				"Service Region": "region-alpha",
			},
			wantLen: 3,
			checkKey: func(t *testing.T, revisions []*messaging.Revision) {
				// First should be summary
				if key, ok := revisions[0].Key(); !ok || key != "summary" {
					t.Errorf("expected first key 'summary', got %q", key)
				}
				// Should have both fictional custom fields.
				foundAssetName := false
				foundServiceRegion := false
				for _, rev := range revisions[1:] {
					if key, ok := rev.Key(); ok {
						if key == "Asset Name" {
							foundAssetName = true
							if val, ok := rev.Content(messaging.FormatText); !ok || val != "asset-0001" {
								t.Errorf("expected Asset Name value 'asset-0001', got %v", val)
							}
						}
						if key == "Service Region" {
							foundServiceRegion = true
							if val, ok := rev.Content(messaging.FormatText); !ok || val != "region-alpha" {
								t.Errorf("expected Service Region value 'region-alpha', got %v", val)
							}
						}
					}
				}
				if !foundAssetName {
					t.Error("Asset Name field not found in revisions")
				}
				if !foundServiceRegion {
					t.Error("Service Region field not found in revisions")
				}
			},
		},
		{
			name:    "fields only, no summary",
			summary: "",
			fields: map[string]any{
				"Status": "Open",
			},
			wantLen: 1,
			checkKey: func(t *testing.T, revisions []*messaging.Revision) {
				if key, ok := revisions[0].Key(); !ok || key != "Status" {
					t.Errorf("expected key 'Status', got %q", key)
				}
			},
		},
		{
			name:    "empty input",
			summary: "",
			fields:  map[string]any{},
			wantLen: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			revisions := fieldsToRevisions(tt.summary, tt.fields)
			if len(revisions) != tt.wantLen {
				t.Errorf("fieldsToRevisions() returned %d revisions, want %d", len(revisions), tt.wantLen)
			}
			if tt.checkKey != nil && len(revisions) > 0 {
				tt.checkKey(t, revisions)
			}
		})
	}
}

func TestWaitForChangeLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name, callback, wantError string
	}{
		{"timeout", "", "timeout waiting for JQL"},
		{"false", "def retry():\n    return False\n", "retry function returned false"},
		{"error", "def retry():\n    return 1 // 0\n", "retry function failed"},
		{"type", "def retry():\n    return 1\n", "retry function must return bool"},
		{"arity", "def retry(a, b):\n    return True\n", "retry function must accept 0 or 1"},
		{"cancel", "def retry():\n    return True\n", "canceled"},
		{"create failure", "", "failed to create signal"},
		{"cleanup failure", "", ""},
		{"legacy", "def retry():\n    return True\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var retry *starlark.Function
			if tc.callback != "" {
				rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules())
				session, err := rt.LoadScript(&scriptrt.Script{Name: "retry.star", Contents: tc.callback})
				if err != nil {
					t.Fatal(err)
				}
				value, err := session.GetGlobal("retry")
				if err != nil {
					t.Fatal(err)
				}
				retry = value.(*starlark.Function)
			}
			if tc.name == "legacy" {
				env.OnGetVersion("jira-wait-for-change-single-registration", workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
			}
			created := 0
			var removed []string
			env.RegisterActivityWithOptions(func(context.Context, map[string]any) (*signalstore.CreateSignalResult, error) {
				created++
				if tc.name == "create failure" {
					return nil, temporal.NewNonRetryableApplicationError("create failed", "test", nil)
				}
				return &signalstore.CreateSignalResult{SignalName: fmt.Sprintf("wait-%d", created)}, nil
			}, activity.RegisterOptions{Name: "signalstore/create_signal"})
			env.RegisterActivityWithOptions(func(ctx context.Context, args signalstore.RemoveSignalArgs) (*signalstore.RemoveSignalResult, error) {
				if ctx.Err() != nil {
					t.Errorf("cleanup context canceled: %v", ctx.Err())
				}
				removed = append(removed, args.SignalName)
				if tc.name == "cleanup failure" {
					return nil, temporal.NewNonRetryableApplicationError("remove failed", "test", nil)
				}
				return &signalstore.RemoveSignalResult{}, nil
			}, activity.RegisterOptions{Name: "signalstore/remove_signal"})
			switch tc.name {
			case "cancel":
				env.RegisterDelayedCallback(env.CancelWorkflow, 500*time.Millisecond)
			case "cleanup failure":
				env.RegisterDelayedCallback(func() { env.SignalWorkflow("wait-1", nil) }, 500*time.Millisecond)
			case "legacy":
				env.RegisterDelayedCallback(func() { env.SignalWorkflow("wait-3", nil) }, 2500*time.Millisecond)
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				request := &LegacyRequest{wi: &WorkItem{ConnectionName: "example", Key: "TEST-1", ID: "1"}}
				return waitForChange(ctx, request, "status = Done", "1s", retry, &starlark.Thread{Name: "retry"})
			})
			err := env.GetWorkflowError()
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("error = %v, want %q", err, tc.wantError)
			}
			wantRemoved := []string{"wait-1"}
			wantCreated := 1
			switch tc.name {
			case "create failure":
				wantRemoved = nil
			case "legacy":
				wantCreated = 3
				wantRemoved = []string{"wait-3", "wait-2", "wait-1"}
			}
			if created != wantCreated || !slices.Equal(removed, wantRemoved) {
				t.Fatalf("created=%d removed=%v; want %d %v", created, removed, wantCreated, wantRemoved)
			}
		})
	}
}

func TestCreateFieldRevision(t *testing.T) {
	tests := []struct {
		name          string
		fieldNameOrID string
		value         any
		wantKey       string
		wantValue     any
	}{
		{
			name:          "string field",
			fieldNameOrID: "Asset Name",
			value:         "asset-0001",
			wantKey:       "Asset Name",
			wantValue:     "asset-0001",
		},
		{
			name:          "numeric field",
			fieldNameOrID: "Priority",
			value:         1,
			wantKey:       "Priority",
			wantValue:     1,
		},
		{
			name:          "custom field ID",
			fieldNameOrID: "customfield_12345",
			value:         "custom value",
			wantKey:       "customfield_12345",
			wantValue:     "custom value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rev := createFieldRevision(tt.fieldNameOrID, tt.value)
			if rev == nil {
				t.Fatal("createFieldRevision() returned nil")
			}

			// Check key
			if key, ok := rev.Key(); !ok || key != tt.wantKey {
				t.Errorf("expected key %q, got %q (ok=%v)", tt.wantKey, key, ok)
			}

			// Check value
			if val, ok := rev.Content(messaging.FormatText); !ok || val != tt.wantValue {
				t.Errorf("expected value %v, got %v (ok=%v)", tt.wantValue, val, ok)
			}

			// Check metadata field ID
			var fieldID string
			if ok := rev.Header(MetadataKeyFieldID, &fieldID); !ok || fieldID != tt.fieldNameOrID {
				t.Errorf("expected metadata field_id %q, got %q (ok=%v)", tt.fieldNameOrID, fieldID, ok)
			}
		})
	}
}

func TestExtractStatus(t *testing.T) {
	tests := []struct {
		name      string
		revisions []*messaging.Revision
		filters   []string
		want      string
	}{
		{
			name: "get current status",
			revisions: []*messaging.Revision{
				messaging.Status(
					messaging.SetContent(messaging.FormatText, "Open")),
			},
			filters: []string{},
			want:    "Open",
		},
		{
			name: "match historical status",
			revisions: []*messaging.Revision{
				messaging.Status(
					messaging.SetContent(messaging.FormatText, "Closed")),
				messaging.Status(
					messaging.SetContent(messaging.FormatText, "In Progress")),
				messaging.Status(
					messaging.SetContent(messaging.FormatText, "Open")),
			},
			filters: []string{"In Progress", "Done"},
			want:    "In Progress",
		},
		{
			name: "case insensitive match",
			revisions: []*messaging.Revision{
				messaging.Status(
					messaging.SetContent(messaging.FormatText, "OPEN")),
			},
			filters: []string{"open"},
			want:    "OPEN",
		},
		{
			name: "no match returns empty",
			revisions: []*messaging.Revision{
				messaging.Status(
					messaging.SetContent(messaging.FormatText, "Open")),
			},
			filters: []string{"Closed", "Done"},
			want:    "",
		},
		{
			name:      "empty revisions",
			revisions: []*messaging.Revision{},
			filters:   []string{},
			want:      "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractStatus(tt.revisions, tt.filters)
			if got != tt.want {
				t.Errorf("extractStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFileFromAttachmentData(t *testing.T) {
	tests := []struct {
		name     string
		data     map[string]any
		wantName string
		wantSize int64
	}{
		{
			name: "complete attachment data",
			data: map[string]any{
				"filename": "test.txt",
				"content":  "https://jira.example.com/attachment/123",
				"size":     float64(1024),
			},
			wantName: "test.txt",
			wantSize: 1024,
		},
		{
			name: "attachment with int size",
			data: map[string]any{
				"filename": "document.pdf",
				"content":  "https://jira.example.com/attachment/456",
				"size":     int64(2048),
			},
			wantName: "document.pdf",
			wantSize: 2048,
		},
		{
			name: "nil data returns nil",
			data: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := fileFromAttachmentData(tt.data)
			if tt.data == nil {
				if file != nil {
					t.Error("fileFromAttachmentData(nil) should return nil")
				}
				return
			}

			if file == nil {
				t.Fatal("fileFromAttachmentData() returned nil")
			}

			if file.Name != tt.wantName {
				t.Errorf("file.Name = %q, want %q", file.Name, tt.wantName)
			}

			if file.Size != tt.wantSize {
				t.Errorf("file.Size = %d, want %d", file.Size, tt.wantSize)
			}

			if file.FileSource != ModuleName+":attachment" {
				t.Errorf("file.FileSource = %q, want %q", file.FileSource, ModuleName+":attachment")
			}
		})
	}
}

func TestCommentRevisionToLegacy(t *testing.T) {
	created := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	selfURL := "https://jira.example.com/rest/api/3/issue/TEST-1/comment/10042"

	adfHelloWorld := map[string]any{
		"body": map[string]any{
			"type":    "doc",
			"version": 1,
			"content": []any{
				map[string]any{
					"type": "paragraph",
					"content": []any{
						map[string]any{"type": "text", "text": "Hello world"},
					},
				},
			},
		},
	}

	tests := []struct {
		name        string
		opts        []messaging.Option
		wantID      string
		wantBody    string
		wantAuthor  CommentAuthor
		wantCreated time.Time
		wantPublic  bool
	}{
		{
			name: "ADF body becomes wiki markup",
			opts: []messaging.Option{
				messaging.SetHeader(MetadataKeyItemHint, selfURL),
				// The read path sets these two headers on every comment.
				messaging.SetHeader("author", &messaging.Author{Name: "Alice", Address: "alice@example.com"}),
				messaging.SetHeader(MetadataKeyAuthorAccountID, "acc-alice"),
				messaging.Timestamp(created),
				messaging.SetContent(FormatComment, adfHelloWorld),
			},
			wantID:      "10042",
			wantBody:    "Hello world",
			wantAuthor:  CommentAuthor{Email: "alice@example.com", Name: "Alice", ID: "acc-alice"},
			wantCreated: created,
			wantPublic:  true,
		},
		{
			name: "no ADF falls back to FormatText",
			opts: []messaging.Option{
				messaging.SetHeader(MetadataKeyItemHint, selfURL),
				messaging.Timestamp(created),
				messaging.SetContent(messaging.FormatText, "fallback text"),
			},
			wantID:      "10042",
			wantBody:    "fallback text",
			wantCreated: created,
			wantPublic:  true,
		},
		{
			name: "JSDPublic false marks not public",
			opts: []messaging.Option{
				messaging.SetHeader(MetadataKeyItemHint, selfURL),
				messaging.SetHeader(MetadataKeyJSDPublic, false),
				messaging.SetContent(messaging.FormatText, "internal note"),
			},
			wantID:     "10042",
			wantBody:   "internal note",
			wantPublic: false,
		},
		{
			name: "visibility restriction marks not public",
			opts: []messaging.Option{
				messaging.SetHeader(MetadataKeyItemHint, selfURL),
				messaging.SetHeader(MetadataKeyCommentVisibility, &CommentVisibility{Type: "role", Value: "Developers"}),
				messaging.SetContent(messaging.FormatText, "role-restricted"),
			},
			wantID:     "10042",
			wantBody:   "role-restricted",
			wantPublic: false,
		},
		{
			name: "missing item_hint leaves ID empty",
			opts: []messaging.Option{
				messaging.SetContent(messaging.FormatText, "no hint"),
			},
			wantBody:   "no hint",
			wantPublic: true,
		},
		{
			name: "non-canonical self URL leaves ID empty",
			opts: []messaging.Option{
				messaging.SetHeader(MetadataKeyItemHint, "https://jira.example.com/random/path"),
				messaging.SetContent(messaging.FormatText, "weird url"),
			},
			wantBody:   "weird url",
			wantPublic: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rev := messaging.Comment(tt.opts...)
			c := commentRevisionToLegacy(rev, true)
			if c.ID != tt.wantID {
				t.Errorf("ID = %q, want %q", c.ID, tt.wantID)
			}
			if c.Body != tt.wantBody {
				t.Errorf("Body = %q, want %q", c.Body, tt.wantBody)
			}
			if author, ok := c.author().(*CommentAuthor); !ok || *author != tt.wantAuthor {
				t.Errorf("author() = %#v, want %+v", c.author(), tt.wantAuthor)
			}
			if !c.Created.Equal(tt.wantCreated) {
				t.Errorf("Created = %v, want %v", c.Created, tt.wantCreated)
			}
			if c.Public != tt.wantPublic {
				t.Errorf("Public = %v, want %v", c.Public, tt.wantPublic)
			}
		})
	}
}

func TestWaitForChangeRetryReceivesOriginalRequest(t *testing.T) {
	var captured *LegacyRequest
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithBuiltin(scriptrt.ModuleFunc(
			"Test callback capture.",
			func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
				return scriptrt.StarDict{
					"capture_request": scriptrt.MakeStarFn(
						"Capture a request.",
						[]scriptrt.Param{{Name: "request", Doc: "The request passed to the retry callback."}},
						[]scriptrt.Return{{Name: "retry"}},
						func(_ *starlark.Thread, value starlark.Value) (bool, error) {
							goValue, err := scriptrt.FromStarValue(value)
							if err != nil {
								return false, err
							}
							var ok bool
							captured, ok = goValue.(*LegacyRequest)
							if !ok {
								return false, fmt.Errorf("callback argument type = %T, want *LegacyRequest", goValue)
							}
							return false, nil
						},
					),
				}
			},
			(&Module{}).StarTypes()...,
		)),
	))
	session, err := rt.LoadScript(&scriptrt.Script{
		Name: "retry.star",
		Contents: `
def retry(request):
    return capture_request(request)
`,
	})
	if err != nil {
		t.Fatalf("loading retry callback: %v", err)
	}
	retryValue, err := session.GetGlobal("retry")
	if err != nil {
		t.Fatalf("getting retry callback: %v", err)
	}
	retry, ok := retryValue.(*starlark.Function)
	if !ok {
		t.Fatalf("retry callback type = %T, want *starlark.Function", retryValue)
	}

	request := (&ServiceManagementLegacyConnection{
		conn:          &Connection{session: session},
		serviceDeskID: 1,
	}).legacyRequest(&WorkItem{ConnectionName: "test", Key: "DEMO-1", ID: "10001"})
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(
		func(context.Context, map[string]any) (*signalstore.CreateSignalResult, error) {
			return &signalstore.CreateSignalResult{SignalName: "jira-status-signal"}, nil
		},
		activity.RegisterOptions{Name: signalstore.ModuleName + "/" + signalstore.ActivityNameCreateSignal},
	)
	env.RegisterActivityWithOptions(
		func(context.Context, signalstore.RemoveSignalArgs) (*signalstore.RemoveSignalResult, error) {
			return &signalstore.RemoveSignalResult{}, nil
		},
		activity.RegisterOptions{Name: signalstore.ModuleName + "/" + signalstore.ActivityNameRemoveSignal},
	)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return waitForChange(ctx, request, "key = PARITY-IMPOSSIBLE", "1ms", retry, &starlark.Thread{Name: "retry"})
	})
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "retry function returned false") {
		t.Fatalf("waitForChange error = %v", err)
	}
	if captured != request {
		t.Fatalf("retry callback request = %p, want original %p", captured, request)
	}
	if !captured.isServiceManagement {
		t.Fatal("retry callback request lost service management ownership")
	}
	if captured.rt != rt {
		t.Fatal("retry callback request lost its script runtime")
	}
}

func TestWaitForChangeReusesRegistration(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	created, removed := 0, 0
	callbacks := 0
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithBuiltin(scriptrt.ModuleFunc(
		"Test retry callback.", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
			return scriptrt.StarDict{"retry_pause": scriptrt.MakeStarFn("Allow a signal during the retry callback.", nil, []scriptrt.Return{{Name: "retry"}}, func(ctx workflow.Context) (bool, error) {
				callbacks++
				if callbacks == 2 {
					env.RegisterDelayedCallback(func() {
						env.SignalWorkflow(fmt.Sprintf("wait-%d", created), nil)
						env.SignalWorkflow("retry-finished", nil)
					}, 0)
					workflow.GetSignalChannel(ctx, "retry-finished").Receive(ctx, nil)
				}
				return true, nil
			})}
		},
	))))
	session, err := rt.LoadScript(&scriptrt.Script{Name: "retry.star", Contents: "def retry():\n    return retry_pause()\n"})
	if err != nil {
		t.Fatal(err)
	}
	value, err := session.GetGlobal("retry")
	if err != nil {
		t.Fatal(err)
	}
	request := &LegacyRequest{wi: &WorkItem{ConnectionName: "example", Key: "TEST-1", ID: "1"}}
	env.RegisterActivityWithOptions(func(context.Context, map[string]any) (*signalstore.CreateSignalResult, error) {
		created++
		return &signalstore.CreateSignalResult{SignalName: fmt.Sprintf("wait-%d", created)}, nil
	}, activity.RegisterOptions{Name: "signalstore/create_signal"})
	env.RegisterActivityWithOptions(func(_ context.Context, args signalstore.RemoveSignalArgs) (*signalstore.RemoveSignalResult, error) {
		removed++
		if args.SignalName != "wait-1" {
			t.Errorf("removed %q, want the original registration", args.SignalName)
		}
		return &signalstore.RemoveSignalResult{}, nil
	}, activity.RegisterOptions{Name: "signalstore/remove_signal"})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		thread := &starlark.Thread{Name: "retry"}
		scriptrt.WithTemporalThreadModifier(ctx)(thread)
		return waitForChange(ctx, request, "status = Done", "1s", value.(*starlark.Function), thread)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if created != 1 || removed != 1 || callbacks != 2 {
		t.Fatalf("created=%d removed=%d callbacks=%d, want one registration, one cleanup, and two callbacks", created, removed, callbacks)
	}
}

// Without jirasm_compat, the author stays a string, so workflows that read it
// replay unchanged: always empty on the read path, since its author header is
// not a string.
func TestCommentAuthorWithoutJirasmCompat(t *testing.T) {
	rev := messaging.Comment(
		messaging.SetHeader("author", &messaging.Author{Name: "Alice", Address: "alice@example.com"}),
		messaging.SetHeader(MetadataKeyAuthorAccountID, "acc-alice"),
		messaging.SetContent(messaging.FormatText, "hi"),
	)
	if got := commentRevisionToLegacy(rev, false).author(); got != "" {
		t.Errorf("author() = %#v, want \"\"", got)
	}
}

// Comment pages read before the read path give the display name, or with
// jirasm_compat the email, display name and account id jirasm gave.
func TestGetCommentsLegacyAuthor(t *testing.T) {
	tests := []struct {
		name         string
		jirasmCompat bool
		want         any
	}{
		{name: "default gives the display name", want: "Alice"},
		{name: "jirasm_compat gives the author", jirasmCompat: true, want: &CommentAuthor{Email: "alice@example.com", Name: "Alice", ID: "acc-alice"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(func(_ context.Context, _ workItemCommentPageArgs) (*workItemCommentPageResult, error) {
				page := &atlassian.WorkItemCommentPageScheme{Comments: []*atlassian.WorkItemCommentScheme{{
					IssueCommentScheme: models.IssueCommentScheme{
						ID:     "10042",
						Author: &models.UserScheme{AccountID: "acc-alice", DisplayName: "Alice", EmailAddress: "alice@example.com"},
					},
				}}}
				return &workItemCommentPageResult{Page: page}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemCommentPage})

			var comments []*Comment
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				var err error
				comments, err = getCommentsLegacy(ctx, &WorkItem{ConnectionName: "test", Key: "TEST-1"}, tt.jirasmCompat)
				return err
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			if len(comments) != 1 {
				t.Fatalf("comments = %+v, want one", comments)
			}
			if got := comments[0].author(); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("author() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// issueFieldsActivity answers the issue fetch from issue (field ID to value),
// names (field ID to display name) and editable (the IDs on the edit screen).
// Like Jira, it returns only the requested fields that are IDs, unless *all
// is requested, leaves out a field excluded with "-<id>", and describes every
// editable field in the edit metadata.
func issueFieldsActivity(issue map[string]any, names map[string]string, editable []string, fetches *[][]string) func(context.Context, workItemGetArgs) (*workItemGetResult, error) {
	return func(_ context.Context, args workItemGetArgs) (*workItemGetResult, error) {
		*fetches = append(*fetches, args.Fields)
		fields := map[string]any{}
		returned := map[string]string{}
		for id, v := range issue {
			if slices.Contains(args.Fields, "-"+id) {
				continue
			}
			if slices.Contains(args.Fields, "*all") || slices.Contains(args.Fields, id) {
				fields[id] = v
				returned[id] = names[id]
			}
		}
		editMeta := map[string]*atlassian.WorkItemFieldMetadata{}
		for _, id := range editable {
			editMeta[id] = &atlassian.WorkItemFieldMetadata{Key: id, Name: names[id]}
		}
		return &workItemGetResult{FieldMap: &atlassian.WorkItemScheme{
			ID:       "10001",
			Key:      "DEMO-1",
			Fields:   fields,
			Names:    returned,
			EditMeta: &atlassian.WorkItemEditMeta{Fields: editMeta},
		}}, nil
	}
}

// createMetaActivity answers the create metadata of project 10000 and issue
// type 200 with fields, in Jira's order, and counts the calls.
func createMetaActivity(fields []*atlassian.WorkItemFieldMetadata, calls *int) func(context.Context, getCreateMetaArgs) (*getCreateMetaResult, error) {
	return func(_ context.Context, args getCreateMetaArgs) (*getCreateMetaResult, error) {
		*calls++
		if args.ProjectID != "10000" || args.IssueTypeID != "200" {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("no create metadata for project %s and issue type %s", args.ProjectID, args.IssueTypeID), "test", nil)
		}
		return &getCreateMetaResult{Total: len(fields), Fields: fields}, nil
	}
}

// With jirasm_compat, fields() returns the values on the issue, as jirasm
// did: by field ID or display name, with rich text as wiki markup, and
// nulls, empty lists and zeros as they are. Like jirasm, it matches each name
// against the create metadata of the connection's project and request type,
// fails on a name it can't match, and then reads every value in one fetch.
func TestGetFieldsJirasmCompat(t *testing.T) {
	severity := map[string]any{"self": "https://jira.example.com/rest/api/3/customFieldOption/1", "value": "High", "id": "1"}
	rootCause := map[string]any{
		"type":    "doc",
		"version": float64(1),
		"content": []any{
			map[string]any{
				"type":    "paragraph",
				"content": []any{map[string]any{"type": "text", "text": "Bad DIMM", "marks": []any{map[string]any{"type": "strong"}}}},
			},
		},
	}
	comments := map[string]any{"comments": []any{map[string]any{"id": "10042"}}, "maxResults": float64(1), "startAt": float64(0), "total": float64(1)}
	issue := map[string]any{
		"summary":  "[demo] node failure",
		"labels":   []any{"hold"},
		"assignee": nil,
		"comment":  comments,
		"created":  "2026-06-29T12:00:00.000+0000",
		// Another context's field with the same name, not on the create
		// screen.
		"customfield_10004": nil,
		"customfield_10005": severity,
		"customfield_10006": []any{},
		"customfield_10007": rootCause,
		"customfield_10008": float64(0),
		"customfield_10010": "R1",
		"customfield_10011": "R2",
	}
	names := map[string]string{
		"summary":           "Summary",
		"labels":            "Labels",
		"assignee":          "Assignee",
		"comment":           "Comment",
		"created":           "Created",
		"customfield_10004": "Severity",
		"customfield_10005": "Severity",
		"customfield_10006": "Asset Serial",
		"customfield_10007": "Root Cause",
		"customfield_10008": "Story Points",
		"customfield_10010": "Rack",
		"customfield_10011": "Rack",
	}
	createMeta := []*atlassian.WorkItemFieldMetadata{
		{FieldID: "summary", Key: "summary", Name: "Summary"},
		{FieldID: "labels", Key: "labels", Name: "Labels"},
		{FieldID: "assignee", Key: "assignee", Name: "Assignee"},
		{FieldID: "customfield_10005", Key: "customfield_10005", Name: "Severity"},
		{FieldID: "customfield_10006", Key: "customfield_10006", Name: "Asset Serial"},
		{FieldID: "customfield_10007", Key: "customfield_10007", Name: "Root Cause"},
		{FieldID: "customfield_10008", Key: "customfield_10008", Name: "Story Points"},
		// Two fields with one name on the create screen.
		{FieldID: "customfield_10010", Key: "customfield_10010", Name: "Rack"},
		{FieldID: "customfield_10011", Key: "customfield_10011", Name: "Rack"},
	}

	tests := []struct {
		name          string
		fields        []string
		noServiceDesk bool
		want          map[string]any
		wantErr       string
		wantFetches   [][]string
	}{
		{
			// The issue has no edit metadata, as on a closed ticket.
			name:   "names and IDs match the create metadata, and values come from one fetch",
			fields: []string{"summary", "labels", "assignee", "Severity", "Asset Serial", "Root Cause", "Story Points"},
			want: map[string]any{
				"summary":      "[demo] node failure",
				"labels":       []any{"hold"},
				"assignee":     nil,
				"Severity":     severity,
				"Asset Serial": []any{},
				"Root Cause":   "*Bad DIMM*",
				"Story Points": float64(0),
			},
			wantFetches: [][]string{{"customfield_10006", "customfield_10007", "customfield_10005", "customfield_10008", "assignee", "labels", "summary"}},
		},
		{
			name:        "a field named by ID",
			fields:      []string{"customfield_10005"},
			want:        map[string]any{"customfield_10005": severity},
			wantFetches: [][]string{{"customfield_10005"}},
		},
		{
			name:        "comment by ID or display name is the comment page",
			fields:      []string{"comment", "Comment"},
			want:        map[string]any{"comment": comments, "Comment": comments},
			wantFetches: [][]string{{"comment"}},
		},
		{
			name:        "of two fields with one name, the last in the create metadata wins, as in jirasm",
			fields:      []string{"Rack"},
			want:        map[string]any{"Rack": "R2"},
			wantFetches: [][]string{{"customfield_10011"}},
		},
		{
			name:    "a field off the create screen fails, as in jirasm",
			fields:  []string{"Created"},
			wantErr: `could not find a field named "Created"`,
		},
		{
			name:   "no fields, no lookup",
			fields: []string{},
			want:   map[string]any{},
		},
		{
			name:          "a connection without a service desk fails",
			fields:        []string{"summary"},
			noServiceDesk: true,
			wantErr:       "jirasm_compat needs a service desk and request type",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var fetches [][]string
			var metaCalls int
			env := newSMLookupEnv(t)
			env.RegisterActivityWithOptions(createMetaActivity(createMeta, &metaCalls),
				activity.RegisterOptions{Name: ModuleName + "/" + ActivityGetCreateMeta})
			env.RegisterActivityWithOptions(issueFieldsActivity(issue, names, nil, &fetches),
				activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemFieldMap})

			lw := &LegacyRequest{wi: &WorkItem{ConnectionName: "test", ID: "10001", Key: "DEMO-1"}, jirasmCompat: true, serviceDeskID: 35, requestTypeID: 69}
			if tt.noServiceDesk {
				lw.serviceDeskID, lw.requestTypeID = 0, 0
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (map[string]any, error) {
				return getFields(ctx, lw, tt.fields)
			})
			if !reflect.DeepEqual(fetches, tt.wantFetches) {
				t.Errorf("fetches = %q, want %q", fetches, tt.wantFetches)
			}
			if wantCalls := len(tt.wantFetches); tt.wantErr == "" && metaCalls != wantCalls {
				t.Errorf("create metadata fetched %d times, want %d", metaCalls, wantCalls)
			}
			err := env.GetWorkflowError()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("workflow error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			var got map[string]any
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("workflow result: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("getFields() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

// jirasm's update_custom_field wrote the first create-metadata field that
// matched the name. With jirasm_compat, update_custom_field does too; without
// it, the name matches on the edit screen, where the last ID wins.
func TestUpdateFieldJirasmCompat(t *testing.T) {
	createMeta := []*atlassian.WorkItemFieldMetadata{
		{FieldID: "customfield_10010", Key: "customfield_10010", Name: "Rack"},
		{FieldID: "customfield_10011", Key: "customfield_10011", Name: "Rack"},
	}
	text := &models.IssueFieldSchemaScheme{Type: "string", Custom: "com.atlassian.jira.plugin.system.customfieldtypes:textfield"}
	editMeta := map[string]*atlassian.WorkItemFieldMetadata{
		"customfield_10010": {Key: "customfield_10010", Name: "Rack", Operations: []string{"set"}, Schema: text},
		"customfield_10011": {Key: "customfield_10011", Name: "Rack", Operations: []string{"set"}, Schema: text},
		// On the edit screen only.
		"customfield_10012": {Key: "customfield_10012", Name: "Row", Operations: []string{"set"}, Schema: text},
	}
	tests := []struct {
		name   string
		compat bool
		field  string
		want   string
	}{
		{name: "with jirasm_compat, the first create-metadata field", compat: true, field: "Rack", want: "customfield_10010"},
		{name: "with jirasm_compat, a field named by ID", compat: true, field: "customfield_10011", want: "customfield_10011"},
		{name: "with jirasm_compat, a name off the create screen is passed on as given", compat: true, field: "Row", want: "customfield_10012"},
		{name: "without it, the edit screen's last field", field: "Rack", want: "customfield_10011"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var metaCalls int
			var written []string
			env := newSMLookupEnv(t)
			env.RegisterActivityWithOptions(createMetaActivity(createMeta, &metaCalls),
				activity.RegisterOptions{Name: ModuleName + "/" + ActivityGetCreateMeta})
			env.RegisterActivityWithOptions(func(_ context.Context, _ workItemGetArgs) (*workItemGetResult, error) {
				return &workItemGetResult{FieldMap: &atlassian.WorkItemScheme{
					ID: "10001", Key: "DEMO-1", Fields: map[string]any{},
					EditMeta: &atlassian.WorkItemEditMeta{Fields: editMeta},
				}}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemFieldMap})
			env.RegisterActivityWithOptions(func(_ context.Context, args workItemEditArgs) (*workItemEditResult, error) {
				written = append(written, workflow.DeterministicKeys(args.Update.Fields)...)
				written = append(written, workflow.DeterministicKeys(args.Update.Operations)...)
				return &workItemEditResult{WorkItem: args.WorkItem}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemUpdate})

			lw := &LegacyRequest{wi: &WorkItem{ConnectionName: "test", ID: "10001", Key: "DEMO-1"}, jirasmCompat: tt.compat, serviceDeskID: 35, requestTypeID: 69}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return updateField(ctx, lw, tt.field, "R9")
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			if !reflect.DeepEqual(written, []string{tt.want}) {
				t.Errorf("wrote %q, want %q", written, []string{tt.want})
			}
		})
	}
}

// A read for comments that sets no start time returns every comment.
func TestReadCommentsWithoutSince(t *testing.T) {
	var fetches [][]string
	issue := map[string]any{
		"comment": map[string]any{"comments": []any{map[string]any{
			"id":           "10042",
			"author":       map[string]any{"accountId": "acc-alice", "displayName": "Alice"},
			"updateAuthor": map[string]any{"accountId": "acc-alice", "displayName": "Alice"},
			"body":         map[string]any{"type": "doc", "version": 1, "content": []any{}},
			"created":      "2026-06-29T12:00:00.000+0000",
			"updated":      "2026-06-29T12:00:00.000+0000",
		}}, "total": 1},
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context, args workItemGetArgs) (*workItemGetResult, error) {
		return issueFieldsActivity(issue, map[string]string{"comment": "Comment"}, []string{"comment"}, &fetches)(ctx, args)
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemFieldMap})
	env.RegisterActivityWithOptions(func(_ context.Context, _ workItemPropertiesArgs) (*workItemPropertiesResult, error) {
		return &workItemPropertiesResult{}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemProperties})
	env.RegisterActivityWithOptions(func(_ context.Context, _ serverInfoArgs) (*serverInfoResult, error) {
		return &serverInfoResult{Info: &models.ServerInformationScheme{BaseURL: "https://jira.example.com"}}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityServerInfo})

	env.ExecuteWorkflow(func(ctx workflow.Context) (int, error) {
		revisions, err := (&WorkItem{ConnectionName: "test", ID: "10001", Key: "DEMO-1"}).Read(ctx, WithFieldParticipation([]string{"comment"}))
		if err != nil {
			return 0, err
		}
		n := 0
		for _, rev := range revisions {
			if rev.Element() == messaging.ElementComment {
				n++
			}
		}
		return n, nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}
	var got int
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("workflow result: %v", err)
	}
	if got != 1 {
		t.Errorf("read %d comments, want 1", got)
	}
}

// commentsIssue returns an issue whose comment page holds one comment per
// created time, each with that author. updated, if set, is when the first
// comment was edited.
func commentsIssue(created []string, updated string) map[string]any {
	comments := []any{}
	for i, c := range created {
		u := c
		if i == 0 && updated != "" {
			u = updated
		}
		user := map[string]any{"accountId": fmt.Sprintf("acc-%d", i), "displayName": fmt.Sprintf("User %d", i)}
		comments = append(comments, map[string]any{
			"id":           fmt.Sprint(10040 + i),
			"author":       user,
			"updateAuthor": user,
			"body":         map[string]any{"type": "doc", "version": 1, "content": []any{}},
			"created":      c,
			"updated":      u,
		})
	}
	return map[string]any{"comment": map[string]any{"comments": comments, "total": len(comments)}}
}

// registerReadActivities registers what a comment read needs: the issue
// fetch, properties and the server URL.
func registerReadActivities(env *testsuite.TestWorkflowEnvironment, issue map[string]any) {
	var fetches [][]string
	env.RegisterActivityWithOptions(issueFieldsActivity(issue, map[string]string{"comment": "Comment"}, []string{"comment"}, &fetches),
		activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemFieldMap})
	env.RegisterActivityWithOptions(func(_ context.Context, _ workItemPropertiesArgs) (*workItemPropertiesResult, error) {
		return &workItemPropertiesResult{}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityWorkItemProperties})
	env.RegisterActivityWithOptions(func(_ context.Context, _ serverInfoArgs) (*serverInfoResult, error) {
		return &serverInfoResult{Info: &models.ServerInformationScheme{BaseURL: "https://jira.example.com"}}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityServerInfo})
}

// jirasm returned comments newest first by created time. With jirasm_compat,
// comments() does too; without it, they keep the read path's order, oldest
// update first.
func TestGetCommentsOrder(t *testing.T) {
	// The 09:00 comment was edited at 12:00.
	issue := commentsIssue([]string{
		"2026-06-29T09:00:00.000+0000",
		"2026-06-29T10:00:00.000+0000",
		"2026-06-29T11:00:00.000+0000",
	}, "2026-06-29T12:00:00.000+0000")
	tests := []struct {
		name         string
		jirasmCompat bool
		want         []int
	}{
		{name: "default keeps the oldest update first", want: []int{10, 11, 9}},
		{name: "jirasm_compat gives the newest first", jirasmCompat: true, want: []int{11, 10, 9}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			registerReadActivities(env, issue)
			env.ExecuteWorkflow(func(ctx workflow.Context) ([]int, error) {
				comments, err := getComments(ctx, &WorkItem{ConnectionName: "test", ID: "10001", Key: "DEMO-1"}, tt.jirasmCompat)
				if err != nil {
					return nil, err
				}
				hours := make([]int, len(comments))
				for i, c := range comments {
					hours[i] = c.Created.UTC().Hour()
				}
				return hours, nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			var got []int
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("workflow result: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("comment hours = %v, want %v", got, tt.want)
			}
		})
	}
}

// A comment's created revision names its author, even when someone else
// edited it or Jira leaves the author or editor out.
func TestReadCommentAuthor(t *testing.T) {
	tests := []struct {
		name     string
		edit     func(comment map[string]any)
		wantName string
	}{
		{name: "no author", edit: func(c map[string]any) { delete(c, "author") }, wantName: ""},
		{name: "no editor", edit: func(c map[string]any) { delete(c, "updateAuthor") }, wantName: "User 0"},
		{
			name: "edited by someone else",
			edit: func(c map[string]any) {
				c["updateAuthor"] = map[string]any{"accountId": "acc-9", "displayName": "User 9"}
			},
			wantName: "User 0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issue := commentsIssue([]string{"2026-06-29T09:00:00.000+0000"}, "")
			tt.edit(issue["comment"].(map[string]any)["comments"].([]any)[0].(map[string]any))

			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			registerReadActivities(env, issue)
			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				wi := &WorkItem{ConnectionName: "test", ID: "10001", Key: "DEMO-1"}
				revisions, err := wi.Read(ctx, WithFieldParticipation([]string{"comment"}), SetSince(time.Time{}))
				if err != nil {
					return "", err
				}
				for _, rev := range revisions {
					var desc string
					if rev.Element() == messaging.ElementComment && rev.Header(messaging.HeaderDescription, &desc) {
						return desc, nil
					}
				}
				return "", errors.New("no comment revision")
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			var got string
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("workflow result: %v", err)
			}
			if want := tt.wantName + " created a comment on "; !strings.HasPrefix(got, want) {
				t.Errorf("description = %q, want it to start with %q", got, want)
			}
		})
	}
}

// Values that cross a workflow boundary are serialised as DurableValues. The
// jirasm_compat author survives that.
func TestJirasmCompatAuthorSurvivesSerialisation(t *testing.T) {
	scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithBuiltin(scriptrt.ModuleFunc(
		"Jira types.",
		func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict { return scriptrt.StarDict{} },
		(&Module{}).StarTypes()...,
	))))
	want := &CommentAuthor{Email: "alice@example.com", Name: "Alice", ID: "acc-alice"}
	encoded, err := json.Marshal(&scriptrt.DurableValue{Value: &Comment{ID: "10042", JirasmAuthor: want}})
	if err != nil {
		t.Fatal(err)
	}
	var decoded scriptrt.DurableValue
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	c, ok := decoded.Value.(*Comment)
	if !ok {
		t.Fatalf("decoded %T, want *Comment", decoded.Value)
	}
	if got := c.author(); !reflect.DeepEqual(got, want) {
		t.Errorf("author() = %#v, want %#v", got, want)
	}
}

// buildQueryJQL keeps the user query inside the scope: it wraps the filter
// and keeps a trailing ORDER BY outside the parentheses.
func TestBuildQueryJQL(t *testing.T) {
	project := map[string]any{"project": "DEMO"}
	tests := []struct {
		name  string
		scope map[string]any
		query string
		want  string
	}{
		{name: "no scope runs the query as written", query: "a = 1 OR b = 2", want: "a = 1 OR b = 2"},
		{name: "filter", scope: project, query: "status = Open", want: `(project = "DEMO") AND (status = Open)`},
		{name: "a top-level OR stays inside the scope", scope: project, query: "issuetype = Bug OR issuetype = Task", want: `(project = "DEMO") AND (issuetype = Bug OR issuetype = Task)`},
		{name: "ORDER BY stays outside", scope: project, query: "status = Open ORDER BY created ASC", want: `(project = "DEMO") AND (status = Open) ORDER BY created ASC`},
		{name: "lower-case order by", scope: project, query: "status = Open\norder  by created", want: `(project = "DEMO") AND (status = Open) order  by created`},
		{name: "only ORDER BY", scope: project, query: "ORDER BY created DESC", want: `(project = "DEMO") ORDER BY created DESC`},
		{name: "ORDER BY in a quoted string is part of the filter", scope: project, query: `summary ~ "order by me" OR summary ~ 'order by you'`, want: `(project = "DEMO") AND (summary ~ "order by me" OR summary ~ 'order by you')`},
		{name: "empty query", scope: project, query: "", want: `(project = "DEMO")`},
		{name: "blank query", scope: project, query: "  \n ", want: `(project = "DEMO")`},
		{name: "ORDER BY right after a parenthesis", scope: project, query: "(a = 1 OR b = 2)ORDER BY created", want: `(project = "DEMO") AND ((a = 1 OR b = 2)) ORDER BY created`},
		{name: "ORDER BY right after a quoted string", scope: project, query: `status = "Open"ORDER BY created`, want: `(project = "DEMO") AND (status = "Open") ORDER BY created`},
		{name: "ORDER BY right before a quoted field", scope: project, query: `status = Open ORDER BY"Due Date"`, want: `(project = "DEMO") AND (status = Open) ORDER BY"Due Date"`},
		{name: "an unbalanced filter stays unwrapped, so Jira rejects it", scope: project, query: "issuetype = Bug) OR (issuetype = Task", want: `(project = "DEMO") AND issuetype = Bug) OR (issuetype = Task`},
		{name: "a parenthesis in a quoted string is not counted", scope: project, query: `summary ~ "a)"`, want: `(project = "DEMO") AND (summary ~ "a)")`},
		{name: "strings are quoted as Go quotes them", scope: map[string]any{`"Request Type"`: `IT\Desk "A"`}, query: "status = Open", want: `("Request Type" = "IT\\Desk \"A\"") AND (status = Open)`},
		{name: "numbers are not quoted", scope: map[string]any{"issuetype": 200}, query: "status = Open", want: `(issuetype = 200) AND (status = Open)`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildQueryJQL(tt.scope, tt.query); got != tt.want {
				t.Errorf("buildQueryJQL() = %q, want %q", got, tt.want)
			}
		})
	}
}

// jirasm returned no requests for an empty query, without searching. A
// blank query is empty too.
func TestQueryRequestsEmptyQueryJirasmCompat(t *testing.T) {
	for _, query := range []string{"", "  \n "} {
		t.Run(fmt.Sprintf("%q", query), func(t *testing.T) {
			// No activities are registered, so any lookup or search fails the test.
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			lc := &ServiceManagementLegacyConnection{
				conn:          &Connection{Name: "test"},
				serviceDeskID: 35,
				requestTypeID: 69,
				jirasmCompat:  true,
			}
			var got []*LegacyRequest
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				var err error
				got, err = lc.queryRequests(ctx, query)
				return err
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			if got == nil || len(got) != 0 {
				t.Errorf("queryRequests(%q) = %#v, want an empty list", query, got)
			}
		})
	}
}

// A failed service desk or request type lookup says which one failed, and
// Jira's 404 stays non-retryable.
func TestSMLookupErrorsNameTheIDs(t *testing.T) {
	notFound := func() error {
		return temporal.NewNonRetryableApplicationError("non-retryable Jira error", "404 Not Found", nil)
	}
	tests := []struct {
		name   string
		lookup func(workflow.Context) error
		want   string
	}{
		{
			name: "service desk",
			lookup: func(ctx workflow.Context) error {
				_, err := executeSMGetServiceDesk(ctx, "test", "35")
				return err
			},
			want: `service desk "35"`,
		},
		{
			name: "request type",
			lookup: func(ctx workflow.Context) error {
				_, err := executeSMGetRequestType(ctx, "test", "35", "69")
				return err
			},
			want: "request type 69 in service desk 35",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(func(_ context.Context, _ smGetServiceDeskArgs) (*smGetServiceDeskResult, error) {
				return nil, notFound()
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivitySMGetServiceDesk})
			env.RegisterActivityWithOptions(func(_ context.Context, _ smGetRequestTypeArgs) (*smGetRequestTypeResult, error) {
				return nil, notFound()
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivitySMGetRequestType})

			var lookupErr error
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				lookupErr = tt.lookup(ctx)
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			if lookupErr == nil || !strings.Contains(lookupErr.Error(), tt.want) {
				t.Errorf("error = %v, want it to name %s", lookupErr, tt.want)
			}
			var appErr *temporal.ApplicationError
			if !errors.As(lookupErr, &appErr) || !appErr.NonRetryable() {
				t.Errorf("error = %v, want a non-retryable application error", lookupErr)
			}
		})
	}
}

// newSMLookupEnv returns a test environment whose service desk 35 is project
// DEMO (ID 10000) and whose request type 69 is "Incident" with issue type 200.
func newSMLookupEnv(t *testing.T) *testsuite.TestWorkflowEnvironment {
	t.Helper()
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(_ context.Context, args smGetServiceDeskArgs) (*smGetServiceDeskResult, error) {
		if args.KeyOrID != "35" {
			return nil, fmt.Errorf("service desk %s not found", args.KeyOrID)
		}
		return &smGetServiceDeskResult{ServiceDeskID: "35", ProjectID: "10000", ProjectKey: "DEMO"}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivitySMGetServiceDesk})
	env.RegisterActivityWithOptions(func(_ context.Context, args smGetRequestTypeArgs) (*smGetRequestTypeResult, error) {
		if args.ServiceDeskID != "35" || args.RequestTypeID != "69" {
			return nil, fmt.Errorf("request type %s/%s not found", args.ServiceDeskID, args.RequestTypeID)
		}
		return &smGetRequestTypeResult{ID: "69", Name: "Incident", IssueTypeID: "200"}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivitySMGetRequestType})
	return env
}

// jirasm scoped every query to the service desk's project, the request
// type's issue type and the request type. jira.sm.legacy does that only with
// jirasm_compat.
func TestLegacyQueryJQL(t *testing.T) {
	tests := []struct {
		name         string
		jirasmCompat bool
		want         string
	}{
		{
			name: "default scopes to the project",
			want: `(project = "DEMO") AND (status = Open) ORDER BY created ASC`,
		},
		{
			name:         "jirasm_compat scopes to the project, issue type and request type",
			jirasmCompat: true,
			want:         `("Request Type" = "Incident" AND issuetype = 200 AND project = "DEMO") AND (status = Open) ORDER BY created ASC`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newSMLookupEnv(t)
			lc := &ServiceManagementLegacyConnection{
				conn:          &Connection{Name: "test"},
				serviceDeskID: 35,
				requestTypeID: 69,
				jirasmCompat:  tt.jirasmCompat,
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				return lc.queryJQL(ctx, "status = Open ORDER BY created ASC")
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			var got string
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("workflow result: %v", err)
			}
			if got != tt.want {
				t.Errorf("queryJQL() = %q, want %q", got, tt.want)
			}
		})
	}
}

// jira.open() runs its start_workflow_when query as written. jira.sm.legacy
// scopes it to its request type, as jirasm did.
func TestStartWorkflowWhenJQL(t *testing.T) {
	tests := []struct {
		name          string
		opts          startWorkflowWhenOpts
		beforeScoping bool
		want          string
		wantErr       string
	}{
		{
			name: "jira.open() query runs as written",
			opts: startWorkflowWhenOpts{ConnectionName: "test", Query: "status = Open"},
			want: "status = Open",
		},
		{
			name: "jira.sm.legacy query is scoped to its request type",
			opts: startWorkflowWhenOpts{ConnectionName: "test", Query: "status = Open", ServiceDeskID: "35", RequestTypeID: "69"},
			want: `("Request Type" = "Incident" AND issuetype = 200 AND project = "DEMO") AND (status = Open)`,
		},
		{
			name:          "a poller started before the scope replays the query as written",
			opts:          startWorkflowWhenOpts{ConnectionName: "test", Query: "status = Open", ServiceDeskID: "35", RequestTypeID: "69"},
			beforeScoping: true,
			want:          "status = Open",
		},
		{
			// Scoped, it would run the bare scope and start a run for every
			// request in it.
			name:    "a blank jira.sm.legacy query fails",
			opts:    startWorkflowWhenOpts{ConnectionName: "test", Query: " \n ", ServiceDeskID: "35", RequestTypeID: "69"},
			wantErr: "cannot use empty query",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := newSMLookupEnv(t)
			if tt.beforeScoping {
				env.OnGetVersion("jira-sm-legacy-start-workflow-when-scope", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				return startWorkflowWhenJQL(ctx, &tt.opts)
			})
			if tt.wantErr != "" {
				if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("workflow error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("workflow failed: %v", err)
			}
			var got string
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatalf("workflow result: %v", err)
			}
			if got != tt.want {
				t.Errorf("startWorkflowWhenJQL() = %q, want %q", got, tt.want)
			}
		})
	}
}
