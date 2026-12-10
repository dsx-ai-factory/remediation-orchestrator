# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# End to end: the choices of an approval. The policy is asked before any person (policy_first, which
# follows require_approval), and the default rules need no policy file. A person who is asked may approve the one call, or have the approval
# remembered for the rest of the workflow run, for the workflow on the cluster, or for the cluster. A
# remembered approval lets a later call run without a question. One item in the policy data lets a tool run
# with nobody asked at all, and a rules directory puts a deployment's own rules in place of the default.
# The model is scripted: an HTTP fake answers each step with the next call. The tests answer the questions
# through the approve route, as the run page does.

load("maestro_test", "assert", "test")

# No policy setting at all: with require_approval on, policy_first is on by default, and that alone turns
# the choices on.
CONFIG = """
[modules.llm]
base_url = "%s"
api_key = "test"
default_model = "scripted"

[modules.kv]

[modules.agent]
require_approval = true
approval_timeout = "2m"
"""

PROGRAM = "approval_choices.star"

# One permission: the workflow "marks" may call mark() on every cluster without a question.
PERMISSION_FILE = "/tmp/approval-choices-policy.json"

PERMISSION = """{"agent": {"permissions": [{"tool": "mark", "workflow": "approval_choices.star/marks", "cluster": "*"}]}}"""

# A deployment's own rules, in place of the default: they refuse a call on the cluster "nowhere" before
# anyone is asked, ask about every other call, and allow an approved call from one approver only.
RULES_DIR = "/tmp/approval-choices-rules"

RULES = """package maestro.agent

import rego.v1

refused contains "mark is not run on the cluster nowhere" if input.params.cluster == "nowhere"

decision := {"allow": false, "answer": "refuse", "deny_reasons": sort(refused)} if {
	count(refused) > 0
} else := {
	"allow": false, "answer": "ask", "deny_reasons": ["no approval"],
	"offer": ["once", "run", "workflow", "cluster"], "cluster": input.params.cluster, "max_ttl_hours": 2,
} if {
	not input.approval
} else := {"allow": true, "answer": "allow", "deny_reasons": []} if {
	input.approval.approver == "operator"
} else := {"allow": false, "answer": "refuse", "deny_reasons": ["the approver is not on the list"]}
"""

def completion(code):
    return {"json": {
        "id": "scripted",
        "object": "chat.completion",
        "created": 0,
        "model": "scripted",
        "choices": [{"index": 0, "message": {"role": "assistant", "content": "```starlark\n" + code + "\n```"}, "finish_reason": "stop"}],
        "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
    }}

def setup(steps, policy = ""):
    # policy is more lines for the agent block: a policy file or a rules directory.
    model = test.http_fake({"POST /chat/completions": [completion(code) for code in steps]})
    return test.environment(scripts = {PROGRAM: "tests/" + PROGRAM}, config = CONFIG % model.url + policy)

def with_permission(steps):
    test.exec(["sh", "-c", "cat > " + PERMISSION_FILE], stdin = PERMISSION)
    return setup(steps, policy = 'policy_data_file = "%s"\n' % PERMISSION_FILE)

def with_own_rules(steps):
    test.exec(["sh", "-c", "mkdir -p " + RULES_DIR + " && cat > " + RULES_DIR + "/own.rego"], stdin = RULES)
    return setup(steps, policy = 'policy_rules_dir = "%s"\n' % RULES_DIR)

def calls(env):
    # Every call of the marked tool, in order: how the approval ended, whose approval it was, how far the
    # person's choice reached, the remembered approval the call ran on, and what the policy said.
    rows = env.sql.query("""
        SELECT c.approval_result AS approval, c.approved_by AS approver, COALESCE(c.approval_choice, '') AS choice,
               COALESCE(c.approval_grant_id::text, '') AS ran_on, c.policy_decision AS policy
        FROM agent_tool_calls c WHERE c.tool_name = 'mark' ORDER BY c.id""")
    return [[row["approval"], row["approver"], row["choice"], row["ran_on"], row["policy"]] for row in rows]

def reasons(env):
    # The policy's reasons on every call of the marked tool, in order, as text.
    rows = env.sql.query("SELECT COALESCE(policy_reasons::text, '') AS reasons FROM agent_tool_calls WHERE tool_name = 'mark' ORDER BY id")
    return [row["reasons"] for row in rows]

def remembered(env):
    rows = env.sql.query("""
        SELECT scope, cluster, workflow_name, granted_by, use_count, (revoked_at IS NOT NULL) AS revoked
        FROM agent_approval_grants ORDER BY id""")
    return [[row["scope"], row["cluster"], row["workflow_name"], row["granted_by"], row["use_count"], row["revoked"]] for row in rows]

def executions(env, label):
    # How often mark() ran for the run started with this label: the stand-in counts each execution in kv, so the
    # effect of the gate is read apart from the records. A call that was denied or refused leaves no count.
    rows = env.sql.query(
        "SELECT (value->>'count')::numeric::int AS executions FROM kv_stores WHERE collection = 'approval_choices' AND key = @key",
        args = {"key": "executions/" + label},
    )
    return rows[0]["executions"] if len(rows) > 0 else 0

def start(env, workflow, label, where = "test-rig", stages = 1):
    return env.start(PROGRAM, workflow, args = {"cluster": where, "run_label": label, "stages": stages})

def run_unasked(env, workflow, label, where = "test-rig"):
    # The run is started the way every other run of these tests is, so it carries the workflow's name. Nobody
    # answers: a run that asked a person would not end before the test's time is up.
    start(env, workflow, label, where = where).wait()

# The one call, as before: the next call of the same tool asks again, and nothing is remembered. No policy
# file is configured, and the question offers every choice.
def test_this_call_only_asks_again():
    env = setup(["mark()", "mark()", 'choose("DONE", "two markers")'])
    run = start(env, "marks", "once")
    first = env.answer_approval("approve", actor = "operator")
    assert.eq(first["tool"], "mark")
    assert.eq(first["offer"], ["once", "run", "workflow", "cluster"])
    env.answer_approval("approve", actor = "operator")
    run.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "once", "", "allow"],
        ["approved", "operator", "once", "", "allow"],
    ])
    assert.eq(remembered(env), [])
    assert.eq(executions(env, "once"), 2)

# For the rest of the run: the second call of the same agent and the call of the run's second agent run on
# the remembered approval. Another run of the same workflow asks again.
def test_the_rest_of_the_run_covers_every_agent_of_that_run():
    env = setup([
        "mark()",
        "mark()",
        'choose("DONE", "first agent")',
        "mark()",
        'choose("DONE", "second agent")',
        "mark()",
        'choose("NOT_DONE", "denied")',
    ])
    run = start(env, "marks", "run", stages = 2)
    env.answer_approval("approve", actor = "operator", choice = "run")
    run.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "run", "", "allow"],
        ["approved", "operator", "", "1", "allow"],
        ["approved", "operator", "", "1", "allow"],
    ])
    assert.eq([row[0] for row in remembered(env)], ["run"])
    assert.eq(remembered(env)[0][4], 2)
    assert.eq(executions(env, "run"), 3)

    again = start(env, "marks", "next run")
    asked = env.answer_approval("deny", actor = "operator")
    assert.eq(asked["tool"], "mark")
    again.wait()
    assert.eq(calls(env)[3], ["denied", "operator", "", "", None])
    assert.eq(executions(env, "next run"), 0)

# For the workflow: the next run of that workflow is not asked; another workflow on the same cluster is.
def test_the_workflow_choice_holds_for_that_workflow_only():
    env = setup([
        "mark()",
        'choose("DONE", "asked")',
        "mark()",
        'choose("DONE", "not asked")',
        "mark()",
        'choose("DONE", "the other workflow")',
    ])
    run = start(env, "marks", "first")
    env.answer_approval("approve", actor = "operator", choice = "workflow")
    run.wait()
    run_unasked(env, "marks", "second")
    other = start(env, "other_marks", "third")
    env.answer_approval("approve", actor = "operator")
    other.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "workflow", "", "allow"],
        ["approved", "operator", "", "1", "allow"],
        ["approved", "operator", "once", "", "allow"],
    ])
    assert.eq(remembered(env), [["workflow", "test-rig", PROGRAM + "/marks", "operator", 1, False]])
    assert.eq([executions(env, label) for label in ["first", "second", "third"]], [1, 1, 1])

# For the cluster: every workflow there runs on it. A call that names no cluster is not covered, is offered
# the one call and the rest of the run only, and the route refuses a wider choice for it.
def test_the_cluster_choice_holds_for_every_workflow_there():
    env = setup([
        "mark()",
        'choose("DONE", "asked")',
        "mark()",
        'choose("DONE", "the other workflow, not asked")',
        "mark()",
        'choose("DONE", "no cluster")',
    ])
    run = start(env, "marks", "first")
    env.answer_approval("approve", actor = "operator", choice = "cluster")
    run.wait()
    run_unasked(env, "other_marks", "second")

    elsewhere = start(env, "marks", "third", where = "")
    assert.fails(lambda: env.answer_approval("approve", actor = "operator", choice = "cluster"), "not offered")
    asked = env.answer_approval("approve", actor = "operator")
    assert.eq(asked["offer"], ["once", "run"])
    elsewhere.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "cluster", "", "allow"],
        ["approved", "operator", "", "1", "allow"],
        ["approved", "operator", "once", "", "allow"],
    ])
    assert.eq(remembered(env), [["cluster", "test-rig", PROGRAM + "/marks", "operator", 1, False]])
    assert.eq([executions(env, label) for label in ["first", "second", "third"]], [1, 1, 1])

# A revoked approval is not run on: the next call asks again.
def test_a_revoked_approval_asks_again():
    env = setup([
        "mark()",
        'choose("DONE", "asked")',
        "mark()",
        'choose("NOT_DONE", "denied")',
    ])
    run = start(env, "marks", "first")
    env.answer_approval("approve", actor = "operator", choice = "cluster")
    run.wait()
    env.sql.execute("UPDATE agent_approval_grants SET revoked_at = now(), revoked_by = 'operator' WHERE id = 1")
    again = start(env, "marks", "second")
    env.answer_approval("deny", actor = "operator")
    again.wait()
    assert.eq(calls(env), [
        ["approved", "operator", "cluster", "", "allow"],
        ["denied", "operator", "", "", None],
    ])
    assert.eq(remembered(env)[0][5], True)
    assert.eq([executions(env, label) for label in ["first", "second"]], [1, 0])

# One item in the policy data: the workflow it names runs the tool with nobody asked, and the record names
# the item. Another workflow is still asked.
def test_a_permission_runs_the_tool_without_a_question():
    env = with_permission([
        "mark()",
        'choose("DONE", "not asked")',
        "mark()",
        'choose("DONE", "the other workflow, asked")',
    ])
    run_unasked(env, "marks", "permitted")
    other = start(env, "other_marks", "asked")
    env.answer_approval("approve", actor = "operator")
    other.wait()
    assert.eq(calls(env), [
        ["not_required", None, "", "", "allow"],
        ["approved", "operator", "once", "", "allow"],
    ])
    assert.true("ran on permission 0 of the policy data (tool mark, workflow approval_choices.star/marks, cluster *)" in reasons(env)[0])
    assert.eq(remembered(env), [])
    assert.eq([executions(env, label) for label in ["permitted", "asked"]], [1, 1])

# A rules directory replaces the default rules. These refuse an approval by a person who is not on their
# list, after the approval, and nothing is remembered.
def test_an_approval_the_policy_refuses_is_not_remembered():
    env = with_own_rules(["mark()", 'choose("NOT_DONE", "refused")'])
    run = start(env, "marks", "stranger")
    env.answer_approval("approve", actor = "stranger", choice = "cluster")
    run.wait()
    assert.eq(calls(env), [["approved", "stranger", "cluster", "", "deny"]])
    assert.true("the approver is not on the list" in reasons(env)[0])
    assert.eq(remembered(env), [])
    assert.eq(executions(env, "stranger"), 0)

# A call the rules refuse whatever a person says is refused before anyone is asked.
def test_a_hard_refusal_asks_nobody():
    env = with_own_rules(["mark()", 'choose("NOT_DONE", "refused")'])
    run_unasked(env, "marks", "nowhere", where = "nowhere")
    assert.eq(calls(env), [["not_required", None, "", "", "deny"]])
    assert.true("mark is not run on the cluster nowhere" in reasons(env)[0])
    assert.true("no approval" not in reasons(env)[0])
    assert.eq(executions(env, "nowhere"), 0)
