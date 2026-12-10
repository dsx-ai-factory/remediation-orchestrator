# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

package maestro.agent_test

import rego.v1

import data.maestro.agent

# A call with a person's approval for this code that has not ended: what the policy is asked after the wait.
good := {
	"tenant": "default",
	"agent_label": "renewal",
	"tool": "renew_certificate",
	"code": "renew_certificate()",
	"code_hash": "sha256:abc",
	"params": {"cluster": "cluster-a", "host": "node-17"},
	"approval": {"approver": "jdoe", "approved_at": "2026-10-28T10:00:00Z", "code_hash": "sha256:abc", "expires_at": "2026-10-28T10:30:00Z"},
	"now": "2026-10-28T10:10:00Z",
	"started_by": "operator",
}

# The same call before any person is asked: no approval, the workflow and the run it belongs to.
first := object.union(object.remove(good, ["approval"]), {
	"workflow": "renewals",
	"run_scope": {"workflow_id": "wf-1", "run_id": "run-1"},
})

row := {
	"id": "41", "scope": "cluster", "tool": "renew_certificate", "cluster": "cluster-a",
	"workflow": "renewals", "run_workflow_id": "wf-1", "run_run_id": "run-1",
	"code_hash": "sha256:abc", "granted_by": "jdoe",
	"granted_at": "2026-10-28T09:00:00Z", "expires_at": "2026-10-29T09:00:00Z",
}

with_rows(rows) := object.union(first, {"grants": rows})

with_params(obj, p) := object.union(object.remove(obj, ["params"]), {"params": p})

without_approval_field(field) := object.union(object.remove(good, ["approval"]), {"approval": object.remove(good.approval, [field])})

narrowed := {"tools": {
	"renew_certificate": {"remember": "cluster", "max_ttl_hours": 48},
	"restart_service": {"remember": "workflow"},
	"drain_node": {"remember": "once"},
}}

# --- the empty default: no data document ------------------------------------------------------------

test_empty_default_asks_first if {
	d := agent.decision with input as first
	d.answer == "ask"
	d.allow == false
	d.deny_reasons == ["no approval"]
	d.offer == ["once", "run", "workflow", "cluster"]
	d.cluster == "cluster-a"
	d.max_ttl_hours == 24
}

test_empty_default_allows_an_approved_call if {
	d := agent.decision with input as good
	d == {"allow": true, "answer": "allow", "deny_reasons": []}
	agent.allow with input as good
}

test_empty_default_knows_no_tool_by_name if {
	every tool in ["drop_everything", "anything_else"] {
		d := agent.decision with input as object.union(good, {"tool": tool})
		d.answer == "allow"
	}
}

test_an_empty_agent_section_is_the_default if {
	d := agent.decision with input as first with data.agent as {}
	d.answer == "ask"
	d.offer == ["once", "run", "workflow", "cluster"]
}

test_a_call_that_did_not_wait_is_refused if {
	# Asked after the wait with no approval on record: allow stays false and the reason says why.
	d := agent.decision with input as object.remove(good, ["approval"])
	d.allow == false
	d.deny_reasons == ["no approval"]
	not agent.allow with input as object.remove(good, ["approval"])
}

test_empty_input_is_refused if {
	d := agent.decision with input as {}
	d.answer == "refuse"
	d.allow == false
	d.deny_reasons == ["required field missing: code_hash", "required field missing: tool"]
}

# --- the approval ----------------------------------------------------------------------------------

test_deny_hash_mismatch if {
	d := agent.decision with input as object.union(good, {"code_hash": "sha256:other"})
	d.answer == "refuse"
	d.deny_reasons == ["approval does not match this code"]
}

test_deny_approval_without_code_hash if {
	d := agent.decision with input as without_approval_field("code_hash")
	d.answer == "refuse"
	"approval code hash missing" in d.deny_reasons
	empty := agent.decision with input as object.union(good, {"approval": {"code_hash": ""}})
	empty.answer == "refuse"
	"approval code hash missing" in empty.deny_reasons
}

test_deny_approval_without_approver if {
	d := agent.decision with input as without_approval_field("approver")
	d.answer == "refuse"
	d.deny_reasons == ["approval has no approver"]
	unnamed := agent.decision with input as object.union(good, {"approval": {"approver": ""}})
	unnamed.answer == "refuse"
	unnamed.deny_reasons == ["approval has no approver"]
}

test_deny_expired if {
	d := agent.decision with input as object.union(good, {"now": "2026-10-28T10:31:00Z"})
	d.answer == "refuse"
	d.deny_reasons == ["approval expired"]
}

test_deny_expired_at_the_expiry_instant if {
	d := agent.decision with input as object.union(good, {"now": "2026-10-28T10:30:00Z"})
	d.deny_reasons == ["approval expired"]
}

test_allow_an_approval_without_an_expiry if {
	# approval_timeout unset: the wait is open and the approval carries no end.
	open := without_approval_field("expires_at")
	d := agent.decision with input as open
	d.answer == "allow"
	late := agent.decision with input as object.union(open, {"now": "2027-01-01T00:00:00Z"})
	late.answer == "allow"
}

test_deny_unreadable_times if {
	bad_expiry := agent.decision with input as object.union(good, {"approval": object.union(good.approval, {"expires_at": "soon"})})
	bad_expiry.answer == "refuse"
	"approval expiry unreadable" in bad_expiry.deny_reasons
	bad_now := agent.decision with input as object.union(good, {"now": "now"})
	bad_now.answer == "refuse"
	"current time unreadable" in bad_now.deny_reasons
	no_now := agent.decision with input as object.remove(good, ["now"])
	no_now.answer == "refuse"
	"required field missing: now" in no_now.deny_reasons
}

test_deny_missing_code_hash if {
	d := agent.decision with input as object.remove(good, ["code_hash"])
	d.answer == "refuse"
	"required field missing: code_hash" in d.deny_reasons
	empty := agent.decision with input as object.union(good, {"code_hash": ""})
	"required field missing: code_hash" in empty.deny_reasons
}

test_deny_missing_tool if {
	d := agent.decision with input as object.remove(first, ["tool"])
	d.answer == "refuse"
	d.deny_reasons == ["required field missing: tool"]
}

test_decision_shape if {
	d := agent.decision with input as object.union(good, {"code_hash": "sha256:other"})
	object.keys(d) == {"allow", "answer", "deny_reasons"}
	asked := agent.decision with input as first
	object.keys(asked) == {"allow", "answer", "deny_reasons", "offer", "cluster", "max_ttl_hours"}
}

# --- permissions -----------------------------------------------------------------------------------

permit(items) := {"permissions": items}

test_one_item_lets_every_workflow_run_a_tool if {
	d := agent.decision with input as first with data.agent as permit([{"tool": "renew_certificate", "workflow": "*", "cluster": "*"}])
	d == {
		"allow": true, "answer": "allow", "deny_reasons": [],
		"grant": {"layer": "permission", "id": "0", "scope": "tool renew_certificate, workflow *, cluster *"},
	}
	other := agent.decision with input as object.union(first, {"workflow": "anything"}) with data.agent as permit([{"tool": "renew_certificate", "workflow": "*", "cluster": "*"}])
	other.answer == "allow"
}

test_a_permission_names_its_tool if {
	d := agent.decision with input as object.union(first, {"tool": "drain_node"}) with data.agent as permit([{"tool": "renew_certificate", "workflow": "*", "cluster": "*"}])
	d.answer == "ask"
}

test_a_permission_for_one_workflow_or_cluster_holds_there_only if {
	items := permit([{"tool": "renew_certificate", "workflow": "renewals", "cluster": "cluster-a"}])
	here := agent.decision with input as first with data.agent as items
	here.answer == "allow"
	other_workflow := agent.decision with input as object.union(first, {"workflow": "audits"}) with data.agent as items
	other_workflow.answer == "ask"
	other_cluster := agent.decision with input as with_params(first, {"cluster": "cluster-b"}) with data.agent as items
	other_cluster.answer == "ask"
	no_workflow := agent.decision with input as object.remove(first, ["workflow"]) with data.agent as items
	no_workflow.answer == "ask"
	no_cluster := agent.decision with input as with_params(first, {}) with data.agent as items
	no_cluster.answer == "ask"
}

test_a_call_without_a_cluster_is_covered_by_the_wildcard_only if {
	d := agent.decision with input as with_params(first, {}) with data.agent as permit([{"tool": "renew_certificate", "workflow": "renewals", "cluster": "*"}])
	d.answer == "allow"
}

test_the_first_matching_permission_is_named if {
	items := permit([
		{"tool": "drain_node", "workflow": "*", "cluster": "*"},
		{"tool": "renew_certificate", "workflow": "renewals", "cluster": "*"},
		{"tool": "renew_certificate", "workflow": "*", "cluster": "*"},
	])
	d := agent.decision with input as first with data.agent as items
	d.grant.id == "1"
	d.grant.scope == "tool renew_certificate, workflow renewals, cluster *"
}

test_a_permission_is_named_before_a_remembered_approval if {
	d := agent.decision with input as with_rows([row]) with data.agent as permit([{"tool": "renew_certificate", "workflow": "*", "cluster": "*"}])
	d.grant.layer == "permission"
}

test_a_permission_lets_a_call_that_did_not_wait_run if {
	# Asked after the wait with no approval: the permission is what the call runs on.
	d := agent.decision with input as object.remove(good, ["approval"]) with data.agent as permit([{"tool": "renew_certificate", "workflow": "*", "cluster": "*"}])
	d.allow == true
	d.grant.layer == "permission"
}

test_an_approved_call_does_not_need_its_permission if {
	d := agent.decision with input as good with data.agent as permit([{"tool": "renew_certificate", "workflow": "*", "cluster": "*"}])
	d == {"allow": true, "answer": "allow", "deny_reasons": []}
}

test_a_malformed_permission_refuses_every_call if {
	every item in [
		{"tool": "renew_certificate", "workflow": "*"},
		{"tool": "renew_certificate", "workflow": "", "cluster": "*"},
		{"tool": "*", "workflow": "*", "cluster": "*"},
		{"tool": 7, "workflow": "*", "cluster": "*"},
		"renew_certificate",
	] {
		d := agent.decision with input as first with data.agent as permit([{"tool": "renew_certificate", "workflow": "*", "cluster": "*"}, item])
		d.answer == "refuse"
		d.deny_reasons == ["policy data malformed: permission 1 needs a tool by name, a workflow and a cluster, each a string that is not empty"]
		approved := agent.decision with input as good with data.agent as permit([item])
		approved.allow == false
	}
}

test_permissions_that_are_not_a_list_refuse if {
	every value in [{"tool": "renew_certificate"}, "renew_certificate", null, false, 7] {
		d := agent.decision with input as first with data.agent as {"permissions": value}
		d.answer == "refuse"
		d.deny_reasons == ["policy data malformed: data.agent.permissions is not a list"]
	}
}

test_an_agent_section_that_is_not_an_object_refuses if {
	every value in [[], "on", null, false, 7] {
		d := agent.decision with input as first with data.agent as value
		d.answer == "refuse"
		d.deny_reasons == ["policy data malformed: data.agent is not an object"]
		approved := agent.decision with input as good with data.agent as value
		approved.allow == false
	}
}

test_tools_of_the_wrong_shape_refuse if {
	not_an_object := agent.decision with input as first with data.agent as {"tools": ["renew_certificate"]}
	not_an_object.answer == "refuse"
	not_an_object.deny_reasons == ["policy data malformed: data.agent.tools is not an object"]
	entry := agent.decision with input as first with data.agent as {"tools": {"renew_certificate": "cluster"}}
	entry.answer == "refuse"
	entry.deny_reasons == ["policy data malformed: the tool's entry is not an object"]
	other_tool := agent.decision with input as first with data.agent as {"tools": {"drain_node": "cluster"}}
	other_tool.answer == "ask"
}

# --- asked first, and remembered approvals ----------------------------------------------------------

test_first_offers_up_to_the_tool_ceiling if {
	d := agent.decision with input as object.union(first, {"tool": "restart_service"}) with data.agent as narrowed
	d.answer == "ask"
	d.offer == ["once", "run", "workflow"]
	d.max_ttl_hours == 24
	wide := agent.decision with input as first with data.agent as narrowed
	wide.offer == ["once", "run", "workflow", "cluster"]
	wide.max_ttl_hours == 48
}

test_first_offers_once_for_a_tool_the_data_narrows_to_once if {
	d := agent.decision with input as object.union(first, {"tool": "drain_node"}) with data.agent as narrowed
	d.answer == "ask"
	d.offer == ["once"]
}

test_first_offers_once_for_a_ceiling_that_is_not_a_choice if {
	d := agent.decision with input as with_rows([row]) with data.agent as {"tools": {"renew_certificate": {"remember": "forever"}}}
	d.answer == "ask"
	d.offer == ["once"]
}

test_first_offers_once_where_remembering_is_off if {
	every value in [false, "no", 0, null] {
		d := agent.decision with input as first with data.agent as {"remember_approvals": value}
		d.answer == "ask"
		d.offer == ["once"]
	}
	on := agent.decision with input as first with data.agent as {"remember_approvals": true}
	on.offer == ["once", "run", "workflow", "cluster"]
}

test_a_call_that_names_no_cluster_is_remembered_for_its_run_only if {
	d := agent.decision with input as with_params(first, {"host": "node-17"})
	d.answer == "ask"
	d.offer == ["once", "run"]
	d.cluster == ""
}

test_the_cluster_is_the_first_name_the_parameters_carry if {
	by_id := agent.decision with input as with_params(first, {"cluster_id": "c-7", "env": "uat"})
	by_id.cluster == "c-7"
	by_env := agent.decision with input as with_params(first, {"env": "uat"})
	by_env.cluster == "uat"
	not_a_name := agent.decision with input as with_params(first, {"cluster": 7, "env": ""})
	not_a_name.cluster == ""
}

test_cluster_row_allows if {
	d := agent.decision with input as with_rows([row])
	d == {
		"allow": true, "answer": "allow", "deny_reasons": [],
		"grant": {"layer": "remembered", "id": "41", "scope": "cluster", "granted_by": "jdoe", "granted_at": "2026-10-28T09:00:00Z", "expires_at": "2026-10-29T09:00:00Z"},
	}
}

test_row_for_another_tool_cluster_or_code_asks if {
	every change in [{"tool": "restart_service"}, {"cluster": "cluster-b"}, {"code_hash": "sha256:other"}] {
		d := agent.decision with input as with_rows([object.union(row, change)])
		d.answer == "ask"
	}
}

test_workflow_row_holds_for_its_workflow_only if {
	wf := object.union(row, {"scope": "workflow"})
	d := agent.decision with input as with_rows([wf])
	d.answer == "allow"
	d.grant.scope == "workflow"
	other := agent.decision with input as object.union(with_rows([wf]), {"workflow": "audits"})
	other.answer == "ask"
}

test_run_row_holds_for_its_run_only if {
	run := object.union(row, {"scope": "run"})
	d := agent.decision with input as with_rows([run])
	d.answer == "allow"
	d.grant.scope == "run"
	other := agent.decision with input as object.union(with_rows([run]), {"run_scope": {"workflow_id": "wf-1", "run_id": "run-2"}})
	other.answer == "ask"
}

test_run_row_holds_for_a_call_that_names_no_cluster if {
	run := object.union(row, {"scope": "run", "cluster": ""})
	d := agent.decision with input as with_params(with_rows([run]), {})
	d.answer == "allow"
	wider := agent.decision with input as with_params(with_rows([object.union(row, {"cluster": ""})]), {})
	wider.answer == "ask"
}

test_expired_row_asks if {
	d := agent.decision with input as with_rows([object.union(row, {"expires_at": "2026-10-28T10:00:00Z"})])
	d.answer == "ask"
	at_the_instant := agent.decision with input as with_rows([object.union(row, {"expires_at": "2026-10-28T10:10:00Z"})])
	at_the_instant.answer == "ask"
}

test_row_wider_than_the_ceiling_asks if {
	d := agent.decision with input as with_rows([row]) with data.agent as {"tools": {"renew_certificate": {"remember": "run"}}}
	d.answer == "ask"
	d.offer == ["once", "run"]
}

test_rows_are_ignored_where_remembering_is_off if {
	d := agent.decision with input as with_rows([row]) with data.agent as {"remember_approvals": false}
	d.answer == "ask"
	d.offer == ["once"]
}

test_the_narrowest_row_is_the_one_named if {
	rows := [row, object.union(row, {"id": "52", "scope": "run"}), object.union(row, {"id": "47", "scope": "workflow"})]
	d := agent.decision with input as with_rows(rows)
	d.answer == "allow"
	d.grant.id == "52"
}

test_with_an_approval_the_answer_is_allow_or_refuse if {
	ok := agent.decision with input as object.union(good, {"grants": [row]})
	ok == {"allow": true, "answer": "allow", "deny_reasons": []}
	bad := agent.decision with input as object.union(good, {"approval": object.union(good.approval, {"code_hash": "sha256:other"})})
	bad.answer == "refuse"
	bad.deny_reasons == ["approval does not match this code"]
}

# --- rules a deployment adds --------------------------------------------------------------------------

# A hard refusal is reported alone when the policy is asked first, and no row lifts it.
test_first_hard_refusal_asks_nobody if {
	extra := {"this tool is refused on this cluster"}
	d := agent.decision with input as first with agent.hard_deny as extra
	d.answer == "refuse"
	d.allow == false
	d.deny_reasons == ["this tool is refused on this cluster"]
	covered := agent.decision with input as with_rows([row]) with agent.hard_deny as extra
	covered.answer == "refuse"
	permitted := agent.decision with input as first with agent.hard_deny as extra with data.agent as permit([{"tool": "renew_certificate", "workflow": "*", "cluster": "*"}])
	permitted.answer == "refuse"
}

# A reason that a deployment's own rules add to deny_reason still refuses, with an approval and without one.
test_a_reason_added_to_deny_reason_refuses if {
	extra := {"override: this tool is refused here"}
	with_approval := agent.decision with input as good with agent.deny_reason as extra
	with_approval.allow == false
	with_approval.answer == "refuse"
	asked_first := agent.decision with input as with_rows([row]) with agent.deny_reason as extra
	asked_first.answer == "refuse"
	asked_first.deny_reasons == ["override: this tool is refused here"]
}

# A hard refusal is hard by its rule set, not by its text: one that words its reason as an approval rule
# does is not taken for that rule, so a remembered approval that covers the call does not lift it.
test_a_hard_refusal_worded_like_an_approval_rule_refuses if {
	same_text := {"no approval"}
	covered := agent.decision with input as with_rows([row])
	covered.answer == "allow"
	d := agent.decision with input as with_rows([row]) with agent.hard_deny as same_text
	d.answer == "refuse"
	d.allow == false
	d.deny_reasons == ["no approval"]
}
