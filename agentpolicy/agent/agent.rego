# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The default policy for agent tool calls: the decision point for a call of a tool that is marked
# approval_required. Maestro builds the input from facts it holds (the call, the approval it recorded, its
# clock, the live remembered approvals for the tool) and evaluates it in-process (OPA as a library; this
# file is compiled into Maestro, see ../engine.go).
#
# The default is empty: it names no tool, tenant or environment, and it asks a person about every call.
# Two things let a call run without a question:
#
#   - a permission: one item an operator writes into the data document (data.agent.permissions) that names
#     a tool, a workflow and a cluster, with "*" for every workflow or every cluster;
#   - a remembered approval: a person who was asked approved for more than the one call (the rest of the
#     workflow run, the workflow on a cluster, or the cluster), and that approval still holds.
#
# The policy is asked at two points. Asked first, before any person (policy_first in the agent module), it
# has no approval in its input and gives one of three answers: allow, when a permission or a remembered
# approval covers the call; refuse, when a rule in hard_deny refuses, so nobody is asked about a call that
# cannot run; ask otherwise, with the choices a person may be offered. Asked again with the person's
# approval in the input, it answers allow when the approval is for this code and has not ended, and refuse
# otherwise. An engine or data error is a refusal too: Maestro fails closed.
#
# The refusals are two sets. approval_deny is what an approval settles. hard_deny is what no person can
# lift; the default puts only a malformed data document and a call without its own facts there. A
# deployment that needs more (which tenant may run which tool, approver groups, checks on a tool's
# parameters) loads its own rules from a directory (policy_rules_dir), which replaces this file as a
# whole: a copy of this file and one more file in the same package that adds to hard_deny is the shortest
# such rule set.
package maestro.agent

import rego.v1

default allow := false

allow if answer == "allow"

# --- the data document: every key is optional, and no document at all is the default ----------------

default cfg := {}

cfg := data.agent

hard_deny contains "policy data malformed: data.agent is not an object" if not is_object(cfg)

permissions := object.get(cfg, "permissions", []) if is_object(cfg)

hard_deny contains "policy data malformed: data.agent.permissions is not a list" if {
	is_object(cfg)
	not is_array(object.get(cfg, "permissions", []))
}

hard_deny contains sprintf("policy data malformed: permission %d needs a tool by name, a workflow and a cluster, each a string that is not empty", [i]) if {
	is_array(permissions)
	some i, p in permissions
	not well_formed_permission(p)
}

hard_deny contains "policy data malformed: data.agent.tools is not an object" if {
	is_object(cfg)
	not is_object(object.get(cfg, "tools", {}))
}

hard_deny contains "policy data malformed: the tool's entry is not an object" if {
	is_object(cfg)
	tools := object.get(cfg, "tools", {})
	is_object(tools)
	entry := object.get(tools, object.get(input, "tool", ""), {})
	not is_object(entry)
}

# --- the call's own facts (a missing fact refuses) ---------------------------------------------------

hard_deny contains "required field missing: tool" if not well_formed_name(object.get(input, "tool", ""))

hard_deny contains "required field missing: code_hash" if not well_formed_name(object.get(input, "code_hash", ""))

well_formed_name(s) if {
	is_string(s)
	s != ""
}

well_formed_time(t) if {
	is_string(t)
	is_number(time.parse_rfc3339_ns(t))
}

params := object.get(input, "params", {})

# The cluster a call acts on is the one its tool parameters name: "cluster", else "cluster_id", else "env".
# A call that names none acts on no cluster the policy can tell apart, so nothing holds for it "on a
# cluster": a question about it offers the one call and the rest of the run.
cluster_names := [name |
	some key in ["cluster", "cluster_id", "env"]
	name := object.get(params, key, "")
	well_formed_name(name)
]

default cluster := ""

cluster := cluster_names[0] if count(cluster_names) > 0

# --- the approval: it is for this code and has not ended ---------------------------------------------

approval_deny contains "no approval" if not input.approval

approval_deny contains "approval code hash missing" if {
	input.approval
	not well_formed_name(object.get(input.approval, "code_hash", ""))
}

approval_deny contains "approval does not match this code" if {
	input.approval
	input.approval.code_hash != input.code_hash
}

# The approve route names the signed-in person, or "anonymous" where nobody signs in. An approval that
# names nobody did not come through it.
approval_deny contains "approval has no approver" if {
	input.approval
	not well_formed_name(object.get(input.approval, "approver", ""))
}

# An approval that carries no expiry waits as long as the run does (approval_timeout unset). One that
# carries an expiry ends at that instant, as a remembered approval does (covering, below).
approval_deny contains "required field missing: now" if {
	input.approval.expires_at
	not input.now
}

approval_deny contains "approval expiry unreadable" if {
	input.approval.expires_at
	not well_formed_time(input.approval.expires_at)
}

approval_deny contains "current time unreadable" if {
	input.approval.expires_at
	input.now
	not well_formed_time(input.now)
}

approval_deny contains "approval expired" if {
	input.approval.expires_at
	time.parse_rfc3339_ns(input.approval.expires_at) <= time.parse_rfc3339_ns(input.now)
}

# --- the two sets of refusals (see the header); deny_reason is both ----------------------------------

deny_reason contains r if some r in hard_deny

deny_reason contains r if some r in approval_deny

# What no person can lift. hard_deny counts as a set of rules, not by the text of its reasons. A reason
# that a deployment's own rule adds to deny_reason directly is in here too, unless an approval rule gives
# the same text for the same call: deny_reason holds strings and cannot tell the two apart.
refusals := hard_deny | (deny_reason - approval_deny)

# --- permissions: what an operator lets run without a question ---------------------------------------
# One item is {"tool": "<name>", "workflow": "<name or *>", "cluster": "<name or *>"}. The tool is always
# named: an item for every tool would switch the approval off, which is the module's require_approval and
# the tool's own mark. A workflow or cluster that is named must be the call's; a call that names no
# cluster is covered only by "*".

well_formed_permission(p) if {
	is_object(p)
	every key in ["tool", "workflow", "cluster"] {
		well_formed_name(object.get(p, key, ""))
	}
	p.tool != "*"
}

matches(pattern, _) if pattern == "*"

matches(pattern, value) if {
	pattern != "*"
	pattern == value
}

permitting contains i if {
	is_array(permissions)
	some i, p in permissions
	well_formed_permission(p)
	p.tool == input.tool
	matches(p.workflow, object.get(input, "workflow", ""))
	matches(p.cluster, cluster)
}

# --- remembered approvals: an approval a person gave for more than the one call ----------------------
# A person who is asked may approve the call once, or for the rest of the workflow run, for the workflow
# on the call's cluster, or for the cluster. Maestro keeps the wider choices as rows and passes the live
# rows for the tool as input.grants when it asks first. A row covers a call only while everything an
# approval is checked for still holds for it: the same tool, the same cluster, the same code, a life that
# has not ended. A question offers every choice by default. remember_approvals set to false in the data
# offers the one call for every tool; tools.<tool>.remember narrows one tool by naming its widest choice,
# down to "once", and a value that is not a choice reads as "once". Lowering either stops the rows that
# no longer fit from matching; nothing is deleted.

scope_rank := {"once": 0, "run": 1, "workflow": 2, "cluster": 3}

scopes := ["once", "run", "workflow", "cluster"]

remembering if {
	is_object(cfg)
	object.get(cfg, "remember_approvals", true) == true
}

default tool_entry := {}

tool_entry := entry if {
	entry := cfg.tools[input.tool]
	is_object(entry)
}

tool_ceiling := c if {
	c := object.get(tool_entry, "remember", "cluster")
	c in object.keys(scope_rank)
} else := "once"

reach_ceiling := "cluster" if {
	cluster != ""
} else := "run"

ceiling := scopes[min([scope_rank[tool_ceiling], scope_rank[reach_ceiling]])] if {
	remembering
} else := "once"

max_ttl_hours := object.get(tool_entry, "max_ttl_hours", 24)

# The choices a question about this call may offer, narrowest first.
offer := [s | some s in scopes; scope_rank[s] <= scope_rank[ceiling]]

scope_holds(g) if {
	g.scope == "cluster"
	cluster != ""
}

scope_holds(g) if {
	g.scope == "workflow"
	cluster != ""
	g.workflow != ""
	g.workflow == input.workflow
}

scope_holds(g) if {
	g.scope == "run"
	g.run_workflow_id != ""
	g.run_workflow_id == input.run_scope.workflow_id
	g.run_run_id == input.run_scope.run_id
}

covering contains g if {
	remembering
	some g in object.get(input, "grants", [])
	g.tool == input.tool
	g.cluster == cluster
	g.code_hash == input.code_hash
	scope_rank[g.scope] >= 1
	scope_rank[g.scope] <= scope_rank[ceiling]
	scope_holds(g)
	well_formed_time(g.expires_at)
	well_formed_time(input.now)
	time.parse_rfc3339_ns(g.expires_at) > time.parse_rfc3339_ns(input.now)
}

# The narrowest covering row is the one the call runs on; among equals, the lowest id.
ranked := sort([[scope_rank[g.scope], g.id] | some g in covering])

chosen := g if {
	count(ranked) > 0
	some g in covering
	scope_rank[g.scope] == ranked[0][0]
	g.id == ranked[0][1]
}

# --- the answer ------------------------------------------------------------------------------------

default answer := "ask"

answer := "refuse" if count(refusals) > 0

answer := "allow" if {
	count(refusals) == 0
	input.approval
	count(approval_deny) == 0
}

answer := "refuse" if {
	count(refusals) == 0
	input.approval
	count(approval_deny) > 0
}

answer := "allow" if {
	count(refusals) == 0
	not input.approval
	without_a_question
}

without_a_question if count(permitting) > 0

without_a_question if count(covering) > 0

# With an approval in the input the reasons are every refusal. Asked first, a hard refusal is reported
# alone: "no approval" would only hide why the call cannot run.
reasons := sort(deny_reason) if {
	input.approval
} else := sort(refusals) if {
	count(refusals) > 0
} else := [] if {
	answer == "allow"
} else := sort(deny_reason)

# A permission is named before a remembered approval: it is the operator's standing word, and running on
# it uses up nothing.
decision := d if {
	answer == "allow"
	not input.approval
	count(permitting) > 0
	i := min(permitting)
	p := permissions[i]
	d := {
		"allow": true,
		"answer": "allow",
		"deny_reasons": [],
		"grant": {
			"layer": "permission",
			"id": sprintf("%d", [i]),
			"scope": sprintf("tool %s, workflow %s, cluster %s", [p.tool, p.workflow, p.cluster]),
		},
	}
} else := d if {
	answer == "allow"
	not input.approval
	d := {
		"allow": true,
		"answer": "allow",
		"deny_reasons": [],
		"grant": {
			"layer": "remembered",
			"id": chosen.id,
			"scope": chosen.scope,
			"granted_by": chosen.granted_by,
			"granted_at": object.get(chosen, "granted_at", ""),
			"expires_at": chosen.expires_at,
		},
	}
} else := d if {
	answer == "ask"
	d := {
		"allow": false,
		"answer": "ask",
		"deny_reasons": reasons,
		"offer": offer,
		"cluster": cluster,
		"max_ttl_hours": max_ttl_hours,
	}
} else := {
	"allow": allow,
	"answer": answer,
	"deny_reasons": reasons,
}
