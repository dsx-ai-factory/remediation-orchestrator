# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""A stand-in program for the script tests of the approval choices.

One marked tool that writes a marker into the kv store, and a workflow that runs one agent stage or several,
each of which calls the tool. The tool also counts its executions per run label, so a test reads whether a
call ran from the store, apart from the records of the call. It needs only the agent and kv modules.
"""

CHOICES = {
    "DONE": "mark() ran and returned ok.",
    "NOT_DONE": "mark() did not run: it was denied, refused or not answered in time.",
}

PROMPT = """Call mark() as often as you are told, one call per step. Conclude with choose("DONE", DESCRIPTION) when
every call returned ok, and with choose("NOT_DONE", DESCRIPTION) when a call was denied or refused."""

def mark():
    """Write a marker into the kv store (collection approval_choices, key mark/<cluster>) and count this execution under executions/<run label>. A change: it is marked for approval.

    Returns:
        dict: {ok}
    """
    label = param("ctx", "run_label")
    counted = kv.get("approval_choices", "executions/" + label)
    count = (int(counted.value.get("count", 0)) if counted.found else 0) + 1
    kv.set("approval_choices", "executions/" + label, {"count": count})
    kv.set("approval_choices", "mark/" + param("ctx", "cluster"), {"run_label": label})
    return {"ok": True}

def _stages(cluster, run_label, stages):
    choices = []
    for _ in range(stages):
        result = agent.execute(
            PROMPT,
            CHOICES,
            [{"tool": mark, "approval_required": True}],
            {"ctx": {"cluster": cluster, "run_label": run_label}},
            label = "marks",
        )
        choices.append(result.choice)
    return {"choices": choices}

def marks(cluster = "test-rig", run_label = "one", stages = 1):
    """Run the agent stages of one workflow run; each calls the marked tool.

    Args:
        cluster: string, the cluster the call names for the policy; empty names none.
        run_label: string, stored in the marker.
        stages: int, how many agent stages the run starts.

    Returns:
        dict: {choices}, the choice of every stage in order.
    """
    return _stages(cluster, run_label, stages)

def other_marks(cluster = "test-rig", run_label = "other", stages = 1):
    """The same stages under another workflow name, to tell an approval for a workflow from one for a cluster.

    Args:
        cluster: string, the cluster the call names for the policy; empty names none.
        run_label: string, stored in the marker.
        stages: int, how many agent stages the run starts.

    Returns:
        dict: {choices}, the choice of every stage in order.
    """
    return _stages(cluster, run_label, stages)

register_workflow(marks)
register_workflow(other_marks)
