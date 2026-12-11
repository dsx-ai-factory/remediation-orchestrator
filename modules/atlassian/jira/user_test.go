// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jira

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestMatchUserByEmail(t *testing.T) {
	alice := &models.UserScheme{AccountID: "a-1", EmailAddress: "Alice@Example.com", Active: true}
	aliceAgain := &models.UserScheme{AccountID: "a-2", EmailAddress: "alice@example.com", Active: true}
	longerAddress := &models.UserScheme{AccountID: "a-3", EmailAddress: "alice@example.com.au", Active: true}
	hidden := &models.UserScheme{AccountID: "h-1", Active: true}
	inactive := &models.UserScheme{AccountID: "i-1", EmailAddress: "alice@example.com"}

	tests := []struct {
		name    string
		users   []*models.UserScheme
		want    string
		errType string
	}{
		{name: "exact address in any case", users: []*models.UserScheme{longerAddress, alice}, want: "a-1"},
		{name: "lone result with a hidden address", users: []*models.UserScheme{hidden}, want: "h-1"},
		{name: "hidden address among other results", users: []*models.UserScheme{hidden, longerAddress}, errType: "not found"},
		{name: "inactive user", users: []*models.UserScheme{inactive}, errType: "not found"},
		{name: "no results", errType: "not found"},
		{name: "two users with the address", users: []*models.UserScheme{alice, aliceAgain}, errType: "ambiguous"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user, err := matchUserByEmail(tt.users, "alice@example.com")
			if tt.errType != "" {
				var appErr *temporal.ApplicationError
				if !errors.As(err, &appErr) || appErr.Type() != tt.errType || !appErr.NonRetryable() {
					t.Fatalf("matchUserByEmail error = %v, want a non-retryable %q error", err, tt.errType)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if user.AccountID != tt.want {
				t.Fatalf("matchUserByEmail = %s, want %s", user.AccountID, tt.want)
			}
		})
	}
}

func TestFindUserByEmailActivity(t *testing.T) {
	tests := []struct {
		deployment string
		path       string
		param      string
		body       string
		want       findUserByEmailResult
	}{
		{
			deployment: "Cloud",
			path:       "/rest/api/3/user/search",
			param:      "query",
			body:       `[{"accountId":"a-1","displayName":"Alice","emailAddress":"alice@example.com","active":true}]`,
			want:       findUserByEmailResult{AccountID: "a-1", DisplayName: "Alice"},
		},
		{
			deployment: "Server",
			path:       "/rest/api/2/user/search",
			param:      "username",
			body:       `[{"name":"alice","key":"user-1","displayName":"Alice","emailAddress":"alice@example.com","active":true}]`,
			want:       findUserByEmailResult{Name: "alice", DisplayName: "Alice"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.deployment, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/rest/api/2/serverInfo":
					_, _ = io.WriteString(w, `{"deploymentType":"`+tt.deployment+`"}`)
				case tt.path:
					if got := r.URL.Query().Get(tt.param); got != "alice@example.com" {
						t.Errorf("%s = %q, want the email address", tt.param, got)
					}
					_, _ = io.WriteString(w, tt.body)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			worker := &recordingWorker{activities: map[string]any{}}
			registerConnectionActivities(worker, newJiraClientProvider(map[string]*ConnectionConfig{
				"test": basicJiraConnection(server.URL),
			}))
			fn, ok := worker.activities[ModuleName+"/"+ActivityUserFindByEmail].(func(context.Context, findUserByEmailArgs) (*findUserByEmailResult, error))
			if !ok {
				t.Fatal("user lookup activity was not registered with the expected type")
			}
			got, err := fn(context.Background(), findUserByEmailArgs{Connection: &Connection{Name: "test"}, Email: "alice@example.com"})
			if err != nil {
				t.Fatal(err)
			}
			if *got != tt.want {
				t.Fatalf("activity result = %+v, want %+v", *got, tt.want)
			}
		})
	}
}

func TestConnectionFindUser(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(_ context.Context, args findUserByEmailArgs) (*findUserByEmailResult, error) {
		if args.Connection.Name != "example" || args.Email != "alice@example.com" {
			return nil, fmt.Errorf("unexpected lookup of %q on %q", args.Email, args.Connection.Name)
		}
		return &findUserByEmailResult{AccountID: "a-1", DisplayName: "Alice"}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityUserFindByEmail})

	var user *User
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		user, err = (&Connection{Name: "example"}).FindUser(ctx, "alice@example.com")
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if want := (User{AccountID: "a-1", DisplayName: "Alice"}); *user != want {
		t.Fatalf("FindUser = %+v, want %+v", *user, want)
	}
}
