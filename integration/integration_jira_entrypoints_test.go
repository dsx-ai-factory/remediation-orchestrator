// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
)

func makeJiraEntrypointsEnv(t *testing.T, opts ...TestOption) *TestEnvironment {
	t.Helper()

	simTest, err := jirasim.NewJiraSimulator("test")
	if err != nil {
		t.Fatalf("Failed to create test simulator: %v", err)
	}

	return NewTestEnvironment(t,
		append([]TestOption{
			WithModuleConfig("testing", "register_memory_file_source = true"),
			WithModuleConfig("signalstore", ""),
			WithSimulator("jirasim_test", simTest),
		}, opts...)...,
	)
}

func TestJira_OnRequestQuery(t *testing.T) {
	t.Parallel()

	script := `
def on_request_query_callback(work_item):
	"""Callback invoked for each work item matching the JQL query.

	Args:
		work_item: jira.WorkItem, the matching work item.
	"""
	print("work_item.key: %s" % work_item.key)
	print("work_item.id: %s" % work_item.id)

def seed_issue():
	"""Create an issue in project TEST so the poller has something to match.

	Returns:
	    any: workflow result.
	"""
	conn = jira.open("test")
	return conn.workitem("", create = [
		messaging.field("project", "TEST"),
		messaging.field("issuetype", "Bug"),
		messaging.field("summary", "issue for on_request_query test"),
	])
register_workflow(seed_issue)

conn = jira.open("test")
wf = register_workflow(on_request_query_callback)
conn.start_workflow_when("on_request_query_test", wf, "issuetype = Bug")
conn.start_workflow_when("on_request_query_test_nomatch", wf, "issuetype = NotAnIssueTypeThatExists")
`
	scriptName := "test_jira_on_request_query.star"

	env := makeJiraEntrypointsEnv(t, WithScript(scriptName, script))

	// Seed an issue in the simulator so the JQL "project = TEST" returns it
	seedRun := env.RunWorkflow(scriptName, "seed_issue", nil)
	if err := seedRun.Get(t.Context(), nil); err != nil {
		t.Fatalf("seed_issue workflow failed: %v", err)
	}
	t.Logf("seed_issue workflow completed with ID: %v", seedRun.GetID())

	// Trigger the jira request query poller schedule
	scheduleID := fmt.Sprintf("schedule_%s/%s_poller", "jira", scriptrt.EntrypointTypeOnJiraRequestQuery)
	scheduled := temporaltest.TriggerScheduledWorkflowRun(t, t.Context(), env.TemporalService.GetClient(), scheduleID)
	if err := scheduled.Get(t.Context(), nil); err != nil {
		t.Fatalf("failed to get scheduled workflow for %s: %v", scheduleID, err)
	}

	// Callback workflow should have been launched for TEST-1 (the seeded issue)
	wfID := "jira-request-query-on_request_query_test-TEST-1"
	wfRun := env.TemporalService.GetClient().GetWorkflow(t.Context(), wfID, "")
	if err := wfRun.Get(t.Context(), nil); err != nil {
		t.Fatalf("failed to get on_request_query callback workflow result: %v", err)
	}
	requireKeywordSearchAttributeAbsent(t, DescribeWorkflowExecution(t, env, wfRun), "Hostname")

	executions, err := env.TemporalService.GetClient().ListWorkflow(t.Context(), &workflowservice.ListWorkflowExecutionsRequest{
		Query: fmt.Sprintf("WorkflowId = '%s'", wfID),
	})
	if err != nil {
		t.Fatalf("failed to list workflow executions: %v", err)
	}
	if len(executions.Executions) != 1 {
		t.Fatalf("expected 1 workflow execution for %s, got %d", wfID, len(executions.Executions))
	}

	// We should not have any executions for the nomatch workflow
	nomatchWfID := "jira-request-query-on_request_query_test_nomatch-TEST-1"
	nomatchExecutions, err := env.TemporalService.GetClient().ListWorkflow(t.Context(), &workflowservice.ListWorkflowExecutionsRequest{
		Query: fmt.Sprintf("WorkflowId = '%s'", nomatchWfID),
	})
	if err != nil {
		t.Fatalf("failed to list workflow executions: %v", err)
	}
	if len(nomatchExecutions.Executions) != 0 {
		t.Fatalf("expected no workflow execution for %s, got %d", nomatchWfID, len(nomatchExecutions.Executions))
	}
}

// jirasm ran start_workflow_when queries inside the connection's project,
// issue type and request type. jira.sm.legacy does the same, so neither a
// request of another type nor an issue of the same type without the request
// type starts a run. A blank query is rejected like an empty one, rather than
// matching the whole request type.
func TestJiraSMLegacy_StartWorkflowWhenScopedToRequestType(t *testing.T) {
	t.Parallel()

	script := `
BUG = jira.sm.legacy.open("test", 10000, 1)
TASK = jira.sm.legacy.open("test", 10000, 2)
PLATFORM = jira.open("test")

def on_bug_request(work_item):
	"""Callback invoked for each Bug request matching the JQL query.

	Args:
		work_item: jira.WorkItem, the matching work item.
	"""
	print("work_item.key: %s" % work_item.key)

def on_blank_query(work_item):
	"""Callback registered with a blank query, which must never run.

	Args:
		work_item: jira.WorkItem, the matching work item.
	"""
	print("work_item.key: %s" % work_item.key)

def seed_requests():
	"""Create a Bug request, a Task request and a Bug with no request type in project TEST.

	Returns:
	    list: the three keys.
	"""
	return [
		BUG.create_request("bug request").key,
		TASK.create_request("task request").key,
		PLATFORM.workitem("", create = [
			messaging.field("project", "TEST"),
			messaging.field("issuetype", "Bug"),
			messaging.field("summary", "bug with no request type"),
		]).key,
	]
register_workflow(seed_requests)

BUG.start_workflow_when("on_bug_request", register_workflow(on_bug_request), "issuetype in (Bug, Task)")
BUG.start_workflow_when("on_blank_query", register_workflow(on_blank_query), "   ")
`
	scriptName := "test_jira_sm_legacy_start_workflow_when.star"

	env := makeJiraEntrypointsEnv(t, WithScript(scriptName, script))

	seedRun := env.RunWorkflow(scriptName, "seed_requests", nil)
	if err := seedRun.Get(t.Context(), nil); err != nil {
		t.Fatalf("seed_requests workflow failed: %v", err)
	}
	var keys []string
	if err := env.QueryWorkflow(seedRun.GetID(), seedRun.GetRunID(), "seed_requests", &keys); err != nil {
		t.Fatalf("failed to query seed_requests: %v", err)
	}
	if len(keys) != 3 {
		t.Fatalf("seed_requests returned %v, want three keys", keys)
	}
	bugKey, taskKey, plainBugKey := keys[0], keys[1], keys[2]

	scheduleID := fmt.Sprintf("schedule_%s/%s_poller", "jira", scriptrt.EntrypointTypeOnJiraRequestQuery)
	scheduled := temporaltest.TriggerScheduledWorkflowRun(t, t.Context(), env.TemporalService.GetClient(), scheduleID)
	if err := scheduled.Get(t.Context(), nil); err != nil {
		t.Fatalf("failed to get scheduled workflow for %s: %v", scheduleID, err)
	}

	bugWfID := "jira-request-query-on_bug_request-" + bugKey
	if err := env.TemporalService.GetClient().GetWorkflow(t.Context(), bugWfID, "").Get(t.Context(), nil); err != nil {
		t.Fatalf("no run for the Bug request %s: %v", bugKey, err)
	}

	for what, wfID := range map[string]string{
		"the Task request":             "jira-request-query-on_bug_request-" + taskKey,
		"the Bug with no request type": "jira-request-query-on_bug_request-" + plainBugKey,
		"the blank query":              "jira-request-query-on_blank_query-" + bugKey,
	} {
		_, err := env.TemporalService.GetClient().DescribeWorkflowExecution(t.Context(), wfID, "")
		var notFound *serviceerror.NotFound
		if !errors.As(err, &notFound) {
			t.Errorf("%s started run %s (describe error: %v), want none", what, wfID, err)
		}
	}
}

// One poller serves every Jira query registration in the tenant. A
// jira.sm.legacy registration whose request type lookup fails is skipped, and
// the other registrations still start their runs.
func TestJiraSMLegacy_FailingRegistrationIsSkipped(t *testing.T) {
	t.Parallel()

	script := `
HEALTHY = jira.open("test")
BROKEN = jira.sm.legacy.open("test", 10000, 999)

def on_match(work_item):
	"""Callback invoked for each matching work item.

	Args:
		work_item: jira.WorkItem, the matching work item.
	"""
	print("work_item.key: %s" % work_item.key)

def seed_issue():
	"""Create a Bug in project TEST.

	Returns:
	    list: the Bug's key.
	"""
	return [HEALTHY.workitem("", create = [
		messaging.field("project", "TEST"),
		messaging.field("issuetype", "Bug"),
		messaging.field("summary", "bug for the healthy registration"),
	]).key]
register_workflow(seed_issue)

wf = register_workflow(on_match)
BROKEN.start_workflow_when("broken", wf, "issuetype = Bug")
HEALTHY.start_workflow_when("healthy", wf, "issuetype = Bug")
`
	scriptName := "test_jira_sm_legacy_failing_registration.star"

	env := makeJiraEntrypointsEnv(t, WithScript(scriptName, script))

	seedRun := env.RunWorkflow(scriptName, "seed_issue", nil)
	if err := seedRun.Get(t.Context(), nil); err != nil {
		t.Fatalf("seed_issue workflow failed: %v", err)
	}
	var keys []string
	if err := env.QueryWorkflow(seedRun.GetID(), seedRun.GetRunID(), "seed_issue", &keys); err != nil {
		t.Fatalf("failed to query seed_issue: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("seed_issue returned %v, want one key", keys)
	}
	key := keys[0]

	// Request type 999 does not exist. Its lookup must fail at once rather
	// than retry, so the poller finishes well inside this deadline.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	scheduleID := fmt.Sprintf("schedule_%s/%s_poller", "jira", scriptrt.EntrypointTypeOnJiraRequestQuery)
	scheduled := temporaltest.TriggerScheduledWorkflowRun(t, ctx, env.TemporalService.GetClient(), scheduleID)
	if err := scheduled.Get(ctx, nil); err != nil {
		t.Fatalf("poller run failed: %v", err)
	}

	healthyWfID := "jira-request-query-healthy-" + key
	if err := env.TemporalService.GetClient().GetWorkflow(t.Context(), healthyWfID, "").Get(t.Context(), nil); err != nil {
		t.Fatalf("no run for the healthy registration on %s: %v", key, err)
	}
}

// With jirasm_compat, jira.sm.legacy behaves like jirasm: fields() returns
// the issue's values, query_requests is scoped to the request type and
// returns nothing for an empty query, and comment authors carry email, name
// and id. Without it, the author stays a string.
func TestJiraSMLegacy_JirasmCompat(t *testing.T) {
	t.Parallel()

	script := `
BUG = jira.sm.legacy.open("test", 10000, 1, jirasm_compat = True)
TASK = jira.sm.legacy.open("test", 10000, 2, jirasm_compat = True)
BUG_TEXT = jira.sm.legacy.open("test", 10000, 1)

def check(want, got, what):
	if got != want:
		fail("%s: got %r, want %r" % (what, got, want))

def jirasm_compat():
	"""Check raw fields, query scope and comment authors against the simulator."""
	bug = BUG.create_request("compat bug", fields = {
		"Severity": "High",
		"Components": ["Compute", "Network"],
		"labels": ["hold"],
	})
	task = TASK.create_request("compat task")

	raw = bug.fields(["summary", "labels", "assignee", "Severity", "Components"])
	check("compat bug", raw["summary"], "summary with jirasm_compat")
	check(["hold"], raw["labels"], "labels with jirasm_compat")
	check(None, raw["assignee"], "unassigned assignee with jirasm_compat")
	check("High", raw["Severity"]["value"], "Severity with jirasm_compat")
	check(["Compute", "Network"], [v["name"] for v in raw["Components"]], "Components with jirasm_compat")
	text = BUG_TEXT.get_request(bug.key).fields(["Severity"])
	check("string", type(text["Severity"]), "Severity without jirasm_compat")

	check([bug.key], [r.key for r in BUG.query_requests("issuetype in (Bug, Task)")], "query with jirasm_compat")
	check([bug.key], [r.key for r in BUG.query_requests("issuetype = Bug OR issuetype = Task")], "top-level OR with jirasm_compat")
	check(sorted([bug.key, task.key]), sorted([r.key for r in BUG_TEXT.query_requests("issuetype in (Bug, Task)")]), "query without jirasm_compat")
	check([], BUG.query_requests(""), "empty query with jirasm_compat")

	bug.comment("first look")
	check(1, bug.fields(["comment"])["comment"]["total"], "comment page with jirasm_compat")
	author = BUG.get_request(bug.key).comments()[0].author
	check("testuser@example.com", author.email, "comment author email")
	check("Test User", author.name, "comment author name")
	check("testuser-12345", author.id, "comment author id")
	check("", BUG_TEXT.get_request(bug.key).comments()[0].author, "comment author without jirasm_compat")
register_workflow(jirasm_compat)
`
	scriptName := "test_jira_sm_legacy_jirasm_compat.star"

	env := makeJiraEntrypointsEnv(t, WithScript(scriptName, script))

	if err := env.RunWorkflow(scriptName, "jirasm_compat", nil).Get(t.Context(), nil); err != nil {
		t.Fatalf("jirasm_compat workflow failed: %v", err)
	}
}
