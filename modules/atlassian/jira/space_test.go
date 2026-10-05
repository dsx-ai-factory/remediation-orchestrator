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
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/messaging"
)

// Shared by Connection.EnsureWorkItem and the Space wrappers, so the
// key/id vs JQL classification can't drift between paths.
func TestEnsureJQL(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  string
	}{
		{name: "key rewrites to issue =", query: "DEMO-335", want: "issue = DEMO-335"},
		{name: "numeric id rewrites to issue =", query: "12345", want: "issue = 12345"},
		{name: "jql passes through", query: "status = TRIAGE", want: "status = TRIAGE"},
		{name: "empty returns empty", query: "", want: ""},
		{name: "whitespace returns empty", query: "   ", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ensureJQL(tt.query)
			if got != tt.want {
				t.Errorf("ensureJQL=%q want %q", got, tt.want)
			}
		})
	}
}

// Space exposes generic issue API only — no JSM portal routes leak in.
// Those live on ServiceDesk, reached via connection.service_desk(sd_id).
func TestSpaceAttrs(t *testing.T) {
	s := &Space{ConnectionName: "example", ProjectKey: "DEMO"}
	attrs := s.Attrs()
	for _, k := range []string{"connection", "key", "info", "workitem", "workitems", "work_type"} {
		if _, ok := attrs[k]; !ok {
			t.Errorf("Space missing attr %q", k)
		}
	}
	// JSM-only operations live on ServiceDesk. start_workflow_when is
	// connection-only.
	for _, k := range []string{"request", "requests", "request_type", "start_workflow_when", "service_desk_id"} {
		if _, ok := attrs[k]; ok {
			t.Errorf("Space unexpectedly exposes attr %q (belongs to ServiceDesk or Connection)", k)
		}
	}
}

// ServiceDesk exposes JSM portal API only — no generic workitem routes
// leak in. Those live on Space.
func TestServiceDeskAttrs(t *testing.T) {
	sd := &ServiceDesk{ConnectionName: "example", ProjectKey: "DEMO", ServiceDeskID: "123"}
	attrs := sd.Attrs()
	for _, k := range []string{"connection", "key", "service_desk_id", "info", "request", "requests", "request_type"} {
		if _, ok := attrs[k]; !ok {
			t.Errorf("ServiceDesk missing attr %q", k)
		}
	}
	for _, k := range []string{"workitem", "workitems", "work_type", "start_workflow_when"} {
		if _, ok := attrs[k]; ok {
			t.Errorf("ServiceDesk unexpectedly exposes attr %q (belongs to Space or Connection)", k)
		}
	}
}

// prependRevisions is the shared helper that every scope-level create
// path uses to stamp routing fields onto the user-supplied create slice.
// Critical contract: nil-in nil-out so the "find-only" signal
// (create=nil) propagates intact.
func TestPrependRevisions(t *testing.T) {
	user := []*messaging.Revision{
		messaging.Field("summary", messaging.SetContent(messaging.FormatText, "test issue")),
		messaging.Field("issuetype", messaging.SetContent(messaging.FormatText, "Task")),
	}
	stamp := []*messaging.Revision{
		messaging.Field("project", messaging.SetContent(messaging.FormatText, "DEMO")),
	}
	got := prependRevisions(user, stamp...)
	if len(got) != 3 {
		t.Fatalf("expected 3 revs (stamp + 2 user), got %d", len(got))
	}
	if v := FieldValue(got, "project", messaging.FormatText); v != "DEMO" {
		t.Errorf("project field = %v, want %q", v, "DEMO")
	}
	if v := FieldValue(got, "summary", messaging.FormatText); v != "test issue" {
		t.Errorf("user summary lost: got %v", v)
	}

	if got := prependRevisions(nil, stamp...); got != nil {
		t.Errorf("nil create should stay nil, got %v", got)
	}
}
