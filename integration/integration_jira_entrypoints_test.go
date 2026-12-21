// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"errors"
	"fmt"
	"testing"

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
// issue type and request type. jira.sm.legacy does the same, so a request of
// another type in the same project starts no run.
func TestJiraSMLegacy_StartWorkflowWhenScopedToRequestType(t *testing.T) {
	t.Parallel()

	script := `
BUG = jira.sm.legacy.open("test", 10000, 1)
TASK = jira.sm.legacy.open("test", 10000, 2)

def on_bug_request(work_item):
	"""Callback invoked for each Bug request matching the JQL query.

	Args:
		work_item: jira.WorkItem, the matching work item.
	"""
	print("work_item.key: %s" % work_item.key)

def seed_requests():
	"""Create a Bug request and a Task request in project TEST.

	Returns:
	    list: the Bug and Task request keys.
	"""
	return [
		BUG.create_request("bug request").key,
		TASK.create_request("task request").key,
	]
register_workflow(seed_requests)

BUG.start_workflow_when("on_bug_request", register_workflow(on_bug_request), "issuetype in (Bug, Task)")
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
	if len(keys) != 2 {
		t.Fatalf("seed_requests returned %v, want two keys", keys)
	}
	bugKey, taskKey := keys[0], keys[1]

	scheduleID := fmt.Sprintf("schedule_%s/%s_poller", "jira", scriptrt.EntrypointTypeOnJiraRequestQuery)
	scheduled := temporaltest.TriggerScheduledWorkflowRun(t, t.Context(), env.TemporalService.GetClient(), scheduleID)
	if err := scheduled.Get(t.Context(), nil); err != nil {
		t.Fatalf("failed to get scheduled workflow for %s: %v", scheduleID, err)
	}

	bugWfID := "jira-request-query-on_bug_request-" + bugKey
	if err := env.TemporalService.GetClient().GetWorkflow(t.Context(), bugWfID, "").Get(t.Context(), nil); err != nil {
		t.Fatalf("no run for the Bug request %s: %v", bugKey, err)
	}

	taskWfID := "jira-request-query-on_bug_request-" + taskKey
	_, err := env.TemporalService.GetClient().DescribeWorkflowExecution(t.Context(), taskWfID, "")
	var notFound *serviceerror.NotFound
	if !errors.As(err, &notFound) {
		t.Fatalf("the Task request %s started a run (describe error: %v), want none", taskKey, err)
	}
}

// With jirasm_compat, jira.sm.legacy returns jirasm's raw field values and
// scopes query_requests to its request type. Comment authors carry email,
// name and id with or without the option.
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
	})
	task = TASK.create_request("compat task")

	raw = bug.fields(["Severity", "Components"])
	check("High", raw["Severity"]["value"], "Severity with jirasm_compat")
	check(["Compute", "Network"], [v["name"] for v in raw["Components"]], "Components with jirasm_compat")
	text = BUG_TEXT.get_request(bug.key).fields(["Severity"])
	check("string", type(text["Severity"]), "Severity without jirasm_compat")

	check([bug.key], [r.key for r in BUG.query_requests("issuetype in (Bug, Task)")], "query with jirasm_compat")
	check(sorted([bug.key, task.key]), sorted([r.key for r in BUG_TEXT.query_requests("issuetype in (Bug, Task)")]), "query without jirasm_compat")

	bug.comment("first look")
	for conn in [BUG, BUG_TEXT]:
		author = conn.get_request(bug.key).comments()[0].author
		check("testuser@example.com", author.email, "comment author email")
		check("Test User", author.name, "comment author name")
		check("testuser-12345", author.id, "comment author id")
register_workflow(jirasm_compat)
`
	scriptName := "test_jira_sm_legacy_jirasm_compat.star"

	env := makeJiraEntrypointsEnv(t, WithScript(scriptName, script))

	if err := env.RunWorkflow(scriptName, "jirasm_compat", nil).Get(t.Context(), nil); err != nil {
		t.Fatalf("jirasm_compat workflow failed: %v", err)
	}
}
