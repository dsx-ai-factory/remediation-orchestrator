# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Look up a node: a read-only flow through Teleport.
#
# The program reads a short fixed baseline about one node (its Slurm state and reason, who set it
# and when, the jobs on it, its reservations, the orchestrator's own record of it), then lets the
# agent pick further reads from a fixed catalog, one at a time, depending on what the earlier reads
# showed, and returns a short answer.
#
# Every command goes through Teleport with the identity named below. Its Teleport role allows one
# login without sudo, so nothing this program runs can change a host. Every call is bound to two
# hosts: the cluster's Slurm login node and the node asked about. The model picks among the tools;
# it never names a host and never writes a command.

TELEPORT_IDENTITY = "readonly"  # a name under [modules.ssh.teleport.identities]
READ_TIMEOUT = "2m"
READ_ATTEMPTS = 2
OUTPUT_LIMIT = 3000
EXTRA_READS = 6  # how many catalog reads the agent may spend before it must answer

VERDICTS = {
    "IN_SERVICE": "The node is healthy and runs jobs or is ready for them.",
    "OUT_PLANNED": "The node is out of service on purpose (a planned drain, a maintenance reservation) and nothing read points at a fault.",
    "OUT_FAULT": "The node is out of service and the reads show a fault on it.",
    "UNREACHABLE": "The node is down or could not be reached, so its own state could not be read.",
    "NOT_ALLOWED": "Teleport refused the read-only identity on this node, so its own state could not be read.",
    "UNCLEAR": "The reads do not settle why the node is in its state.",
}

def read_gpu_state():
    """Read the GPUs of the node with nvidia-smi. Read-only, a few seconds. Use it when the Slurm reason or an event mentions a GPU, or to confirm the GPUs of a node that should be healthy. Returns ok, exit_code, output, teleport_session_id."""
    r = ssh.execute(
        param("target", "node"),
        "nvidia-smi",
        maximum_attempts = 2,
        activity_timeout = "2m",
        teleport_identity = param("teleport", "identity"),
        allowed_hosts = param("teleport", "bound"),
        maestro = {"use_result": True},
    )
    if r.is_err():
        return {"ok": False, "error": ("access denied by Teleport: this identity is not allowed on this host. " if "access denied by Teleport" in str(r.error) else "") + str(r.error)[-400:]}
    v = r.unwrap()
    return {"ok": True, "exit_code": v.exit_code, "output": (v.stdout + v.stderr)[:3000], "teleport_session_id": v.teleport_session_id}

def read_gpu_diagnostic():
    """Run the short DCGM diagnostic (dcgmi diag -r 1) on the node. Changes nothing, but takes up to a minute and loads the GPUs briefly, so use it only on a node that runs no job and only when the GPU state or the drain reason points at a GPU. Returns ok, exit_code, output, teleport_session_id."""
    r = ssh.execute(
        param("target", "node"),
        "dcgmi diag -r 1",
        maximum_attempts = 2,
        activity_timeout = "5m",
        teleport_identity = param("teleport", "identity"),
        allowed_hosts = param("teleport", "bound"),
        maestro = {"use_result": True},
    )
    if r.is_err():
        return {"ok": False, "error": ("access denied by Teleport: this identity is not allowed on this host. " if "access denied by Teleport" in str(r.error) else "") + str(r.error)[-400:]}
    v = r.unwrap()
    return {"ok": True, "exit_code": v.exit_code, "output": (v.stdout + v.stderr)[:3000], "teleport_session_id": v.teleport_session_id}

def read_slurmd_service():
    """Read whether the Slurm daemon on the node is running (systemctl is-active slurmd). Read-only. Use it when the node is DOWN, not responding, or its state does not match its jobs. Returns ok, exit_code (0 means active), output, teleport_session_id."""
    r = ssh.execute(
        param("target", "node"),
        "systemctl is-active slurmd",
        maximum_attempts = 2,
        activity_timeout = "2m",
        teleport_identity = param("teleport", "identity"),
        allowed_hosts = param("teleport", "bound"),
        maestro = {"use_result": True},
    )
    if r.is_err():
        return {"ok": False, "error": ("access denied by Teleport: this identity is not allowed on this host. " if "access denied by Teleport" in str(r.error) else "") + str(r.error)[-400:]}
    v = r.unwrap()
    return {"ok": True, "exit_code": v.exit_code, "output": (v.stdout + v.stderr)[:3000], "teleport_session_id": v.teleport_session_id}

def read_node_uptime():
    """Read the node's uptime and load (uptime). Read-only. Use it to see whether the node answers at all and whether it restarted recently. An error here means the node could not be reached through Teleport. Returns ok, exit_code, output, teleport_session_id."""
    r = ssh.execute(
        param("target", "node"),
        "uptime",
        maximum_attempts = 2,
        activity_timeout = "2m",
        teleport_identity = param("teleport", "identity"),
        allowed_hosts = param("teleport", "bound"),
        maestro = {"use_result": True},
    )
    if r.is_err():
        return {"ok": False, "error": ("access denied by Teleport: this identity is not allowed on this host. " if "access denied by Teleport" in str(r.error) else "") + str(r.error)[-400:]}
    v = r.unwrap()
    return {"ok": True, "exit_code": v.exit_code, "output": (v.stdout + v.stderr)[:3000], "teleport_session_id": v.teleport_session_id}

def read_partition_overview():
    """Read the state of all nodes of the cluster from the Slurm login node (sinfo -N -l). Read-only. Use it to see whether the node is the only one in its state or part of a wider event. Returns ok, exit_code, output, teleport_session_id."""
    r = ssh.execute(
        param("target", "login"),
        "sinfo -N -l",
        maximum_attempts = 2,
        activity_timeout = "2m",
        teleport_identity = param("teleport", "identity"),
        allowed_hosts = param("teleport", "bound"),
        maestro = {"use_result": True},
    )
    if r.is_err():
        return {"ok": False, "error": ("access denied by Teleport: this identity is not allowed on this host. " if "access denied by Teleport" in str(r.error) else "") + str(r.error)[-400:]}
    v = r.unwrap()
    return {"ok": True, "exit_code": v.exit_code, "output": (v.stdout + v.stderr)[:3000], "teleport_session_id": v.teleport_session_id}

def read_job_queue_again():
    """Read the jobs on the node again from the Slurm login node (squeue for this node). Read-only. Use it only when the baseline's job list may have changed, for example on a draining node. Returns ok, exit_code, output (one job per line: id|user|state|time|name|nodes or reason), teleport_session_id."""
    r = ssh.execute(
        param("target", "login"),
        "squeue -h -w " + param("target", "node") + ' -o "%i|%u|%T|%M|%j|%R"',
        maximum_attempts = 2,
        activity_timeout = "2m",
        teleport_identity = param("teleport", "identity"),
        allowed_hosts = param("teleport", "bound"),
        maestro = {"use_result": True},
    )
    if r.is_err():
        return {"ok": False, "error": ("access denied by Teleport: this identity is not allowed on this host. " if "access denied by Teleport" in str(r.error) else "") + str(r.error)[-400:]}
    v = r.unwrap()
    return {"ok": True, "exit_code": v.exit_code, "output": (v.stdout + v.stderr)[:3000], "teleport_session_id": v.teleport_session_id}

def _short(text, limit = 400):
    """Shortens a text. An error keeps its end, where the cause stands."""
    text = str(text).strip()
    if len(text) <= limit:
        return text
    if "error" in text[:120]:
        return "... " + text[-limit:]
    return text[:limit] + " ..."

def _read(host, command, bound, reads):
    """One read through Teleport. Appends what ran, where and in which Teleport session to reads."""
    r = ssh.execute(
        host,
        command,
        maximum_attempts = READ_ATTEMPTS,
        activity_timeout = READ_TIMEOUT,
        teleport_identity = TELEPORT_IDENTITY,
        allowed_hosts = bound,
        maestro = {"use_result": True},
    )
    if r.is_err():
        reads.append({"host": host, "command": command, "error": _short(r.error)})
        return {"ok": False, "exit_code": -1, "stdout": "", "stderr": "", "error": _short(r.error)}
    v = r.unwrap()
    reads.append({"host": host, "command": command, "exit_code": v.exit_code, "teleport_session_id": v.teleport_session_id})
    return {"ok": True, "exit_code": v.exit_code, "stdout": v.stdout, "stderr": v.stderr, "error": ""}

def _rows(text):
    """Split pipe-separated command output into rows of fields, dropping empty lines."""
    rows = []
    for line in text.splitlines():
        line = line.strip()
        if line and "|" in line:
            rows.append([f.strip() for f in line.split("|")])
    return rows

def _as_list(value):
    if value == None or value == "":
        return []
    if type(value) == "list":
        return [str(v) for v in value]
    return [str(value)]

def _baseline(login, node, cluster, bound, reads):
    facts = {"state": [], "reason": "", "set_by": "", "set_at": "", "jobs": [], "reservations": [], "events": [], "orchestrator_record": "", "could_not_read": []}

    r = _read(login, "scontrol show node %s --json" % node, bound, reads)
    parsed = json.decode(r["stdout"], None) if r["ok"] and r["exit_code"] == 0 else None
    nodes = parsed.get("nodes", []) if type(parsed) == "dict" else []
    if len(nodes) == 1:
        facts["state"] = _as_list(nodes[0].get("state"))
        facts["reason"] = str(nodes[0].get("reason", "") or "")
        facts["reservations"] = [{"name": name} for name in _as_list(nodes[0].get("reservation"))]
    else:
        facts["could_not_read"].append("Slurm state: " + (r["error"] or _short(r["stdout"] + r["stderr"]) or "no answer"))

    r = _read(login, "sacctmgr -n -P show event where nodes=%s format=NodeName,TimeStart,TimeEnd,State,Reason,User" % node, bound, reads)
    if r["ok"] and r["exit_code"] == 0:
        for row in _rows(r["stdout"])[:6]:
            if len(row) >= 6:
                facts["events"].append({"start": row[1], "end": row[2], "state": row[3], "reason": row[4], "user": row[5]})
        for event in facts["events"]:
            if event["end"] in ("Unknown", ""):
                facts["set_by"] = event["user"]
                facts["set_at"] = event["start"]
                break
    else:
        facts["could_not_read"].append("node events: " + (r["error"] or _short(r["stdout"] + r["stderr"])))

    r = _read(login, 'squeue -h -w %s -o "%%i|%%u|%%T|%%M|%%j|%%R"' % node, bound, reads)
    if r["ok"] and r["exit_code"] == 0:
        for row in _rows(r["stdout"])[:20]:
            if len(row) >= 6:
                facts["jobs"].append({"id": row[0], "user": row[1], "state": row[2], "time": row[3], "name": row[4], "where": row[5]})
    else:
        facts["could_not_read"].append("jobs: " + (r["error"] or _short(r["stdout"] + r["stderr"])))

    if facts["reservations"]:
        r = _read(login, "scontrol show reservation --json", bound, reads)
        parsed = json.decode(r["stdout"], None) if r["ok"] and r["exit_code"] == 0 else None
        known = parsed.get("reservations", []) if type(parsed) == "dict" else []
        for reservation in facts["reservations"]:
            for candidate in known:
                if str(candidate.get("name", "")) == reservation["name"]:
                    reservation["flags"] = _as_list(candidate.get("flags"))
                    reservation["state"] = str(candidate.get("state", ""))
                    reservation["nodes"] = str(candidate.get("node_list", ""))

    record = history.last_event(cluster, node, maestro = {"use_result": True})
    if record.is_err():
        facts["orchestrator_record"] = "could not be read: " + _short(record.error, 200)
    elif record.unwrap() == None:
        facts["orchestrator_record"] = "no event recorded for this node"
    else:
        event = record.unwrap()
        broken = history.is_broken(cluster, node, maestro = {"use_result": True})
        facts["orchestrator_record"] = {
            "last_event": str(event.event_type),
            "at": str(event.occurred_at),
            "tags": _short(event.tags, 200),
            "in_an_open_repair": broken.unwrap() if broken.is_ok() else "unknown",
        }
    return facts

def node_lookup(node, question = ""):
    """Look up one node: what state it is in, why, who put it there, and what the evidence says.

    Args:
        node: string, The node's hostname, as the node registry knows it. Example: gpu-node-02
        question: string, Optional. What you want to know, in your own words; leave empty for the standard answer. Example: Why is it drained, and can it go back into service?

    Returns:
        dict: The verdict, a short answer, the facts read and the Teleport session of every read.
    """
    node = str(node).strip()
    question = str(question or "").strip()
    cluster = slurm.get_cluster_id()

    known = noderegistry.get_node_by_hostname(cluster, node, maestro = {"use_result": True})
    if known.is_err() or known.unwrap() == None:
        return {
            "node": node,
            "cluster": cluster,
            "verdict": "REFUSED",
            "answer": "No node named %s is in the node registry of cluster %s, so nothing was read." % (node, cluster),
            "reads": [],
        }
    # The reads below ask Slurm directly, so there is no need to wait for the orchestrator's own Slurm sync
    # (the default waits until that sync has run, which on a deployment with stale Slurm data never ends).
    found = slurm.get_scontrol_node(wait_for_sync = False, maestro = {"use_result": True})
    if found.is_err() or found.unwrap() == None:
        return {
            "node": node,
            "cluster": cluster,
            "verdict": "UNREACHABLE",
            "answer": "No Slurm head node of cluster %s could be reached, so nothing was read: %s" % (cluster, _short(found.error, 200) if found.is_err() else "none is registered"),
            "reads": [],
        }
    login = found.unwrap().hostname
    bound = [login, node]
    reads = []
    facts = _baseline(login, node, cluster, bound, reads)

    prompt = "\n".join([
        "An operator asks about node %s of cluster %s." % (node, cluster),
        ("Their question: " + question) if question else "They want the standard answer: its state, why, who set it and when, its jobs and reservations, and whether anything is wrong with it.",
        "",
        "These facts were already read from Slurm and from the orchestrator's records (JSON):",
        json.encode(facts),
        "",
        "Decide whether further reads are needed to explain the node's state, and run them one at a time. Every tool is read-only.",
        "Pick each read from what the facts and the earlier reads show; do not run a read whose answer you already have, and stop as soon as the evidence is enough.",
        "You may spend at most %d reads. A node that runs a job must not get the GPU diagnostic." % EXTRA_READS,
        "Then conclude with choose(CHOICE, DESCRIPTION). DESCRIPTION is the answer for the operator: at most six short sentences in plain words,",
        "covering the state, the reason, who set it and when, jobs and reservations, what the further reads showed, and what could not be determined.",
        "Leave out what is empty or does not apply: for example, say nothing about who drained a node that is not drained.",
        "A read that fails with 'access denied by Teleport' means the read-only identity is not allowed on that host (choose NOT_ALLOWED and say so);",
        "one that fails with 'no tunnel connection' or a timeout means the node did not answer (UNREACHABLE).",
        "Use only facts from above and from the tool outputs. Do not suggest commands.",
    ])
    wrapped = agent.execute(
        prompt,
        VERDICTS,
        [read_gpu_state, read_gpu_diagnostic, read_slurmd_service, read_node_uptime, read_partition_overview, read_job_queue_again],
        {
            "target": {"node": node, "login": login},
            "teleport": {"identity": TELEPORT_IDENTITY, "bound": bound},
        },
        label = "node-lookup",
        debug_metadata = {"node": node, "cluster": cluster},
        maestro = {"use_result": True},
    )
    if wrapped.is_err():
        verdict = "ERROR"
        answer = "The baseline was read, but the agent could not run: " + _short(wrapped.error)
        agent_summary = {}
    else:
        result = wrapped.unwrap()
        verdict = result.choice
        answer = result.description
        agent_summary = {"iterations": result.iterations_to_choice, "errors": result.total_errors, "max_iterations_reached": result.max_iterations_reached}

    return {
        "node": node,
        "cluster": cluster,
        "verdict": verdict,
        "answer": answer,
        "facts": facts,
        "reads": reads,
        "agent": agent_summary,
        "teleport_identity": TELEPORT_IDENTITY,
        "bound_hosts": bound,
    }

register_workflow(node_lookup)
