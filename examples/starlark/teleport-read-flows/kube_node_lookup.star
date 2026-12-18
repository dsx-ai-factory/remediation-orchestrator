# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Look up a Kubernetes node: the read-only flow of node_lookup.star for a cluster without Slurm.
#
# The program first reads what `kubectl describe node` would show: whether the node is ready and
# schedulable, its taints and conditions, the pods scheduled on it with the state of their
# containers, and the node's latest events. Then the agent picks further reads from a fixed
# catalog, one at a time, depending on what the earlier reads showed, and returns one of the
# outcome options below with a short answer.
#
# Every read goes through the orchestrator's Kubernetes module. The program's guarantee that it
# changes nothing rests on the kubeconfig that module is given: for this flow it must come from an
# identity that may only get, list and watch (a Teleport bot whose role allows those verbs).
# Unlike the SSH module, the Kubernetes module has one kubeconfig for all programs.
#
# The node is fixed by the program. The model picks among the tools; it never names a node, a
# namespace or a pod: the tools that read pods take the unhealthy pods of this node, and the
# module refuses a pod that is not scheduled on it.

NAME_CHARS = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-"

# How many catalog reads the agent may spend before it must answer.
EXTRA_READS = 6

# Node labels shown to the agent when the node has them.
LABEL_KEYS = [
    "node-role.kubernetes.io/control-plane",
    "node.kubernetes.io/instance-type",
    "topology.kubernetes.io/zone",
    "nvidia.com/gpu.present",
]

# A taint with one of these keys is part of a control-plane node's normal state.
CONTROL_PLANE_TAINTS = ["node-role.kubernetes.io/control-plane", "node-role.kubernetes.io/master"]

# Pods in these namespaces, and pods owned by a DaemonSet anywhere, are the node's own agents
# (network, proxy, device plugins): one of them failing is a problem of the node.
SYSTEM_NAMESPACES = ["kube-system"]

# An event of the node with one of these reasons says that it was not ready or did not report for a time.
NOT_READY_REASONS = ["NodeNotReady", "Rebooted"]

# Bounds on what goes into the prompt.
MAX_UNHEALTHY_IN_FACTS = 12
MAX_EVENTS_IN_FACTS = 20
PODS_READ_BY_A_TOOL = 4
LOG_LINES = 25
LOG_BYTES = 1500

# The outcome options: the agent must end with exactly one of them.
OUTCOMES = {
    "IN_SERVICE": "The node is in service (ready and schedulable) and nothing read points at a problem of the node. A workload pod that fails for its own reasons, such as its command or its image name, does not make the node unhealthy: mention it.",
    "IN_SERVICE_DEGRADED": "The node is in service, but a read shows a problem of the node itself: a pressure condition, one of the node's own agents (a DaemonSet pod or a pod in a system namespace) not running, fewer GPUs allocatable than the node has, or pods failing for a reason that lies with the node.",
    "OUT_PLANNED": "The node is out of service on purpose: someone cordoned it or put a taint on it, and nothing read points at a fault or at an outage: its conditions are as they should be, none of its own agents is unhealthy, and the facts hold no went_not_ready. This holds however healthy the node looks. Kubernetes does not record who cordoned a node or why: say so unless a taint or a label names the reason.",
    "OUT_FAULT": "The node reports and is out of service, and the reads show a fault that is still there: its ready condition is False, another condition is not as it should be, a taint that Kubernetes itself set for one, or a cordoned node with an unhealthy agent of its own (unhealthy_agents_of_the_node is not empty), whatever makes that agent fail. Not for a node whose ready condition is Unknown.",
    "OUT_RECOVERED": "The node was not ready or did not report for a time (went_not_ready in the facts, or the node's events), and that is over: the node is ready, its conditions are clear and none of its own agents is unhealthy, but it is still cordoned or tainted. Never for a node whose events show no such time. Kubernetes does not record whether that time was part of planned work: say so. Returning it to service is a person's decision.",
    "UNREACHABLE": "The node does not report to the cluster (its ready condition is Unknown), or the cluster did not answer, so what is wrong on the node could not be read.",
    "NOT_ALLOWED": "Teleport or the cluster refused this identity, so the node could not be read.",
    "UNCLEAR": "The reads do not settle why the node is in its state.",
}

# Whether the node is in service is a fact of the node object, not a judgment: it is in service
# when it is ready, not cordoned and holds no taint that keeps pods away. The agent is told, and
# an outcome that contradicts the fact is corrected below, with the agent's own choice kept.
# Three more facts are checked the same way (_contradicted): a ready condition of Unknown, which
# means the node does not report; an unhealthy agent of the node and a time in which the node was
# not ready, both of which rule out "out of service on purpose".
CORRECTED = {
    "in service": {"OUT_FAULT": "IN_SERVICE_DEGRADED", "OUT_PLANNED": "UNCLEAR", "OUT_RECOVERED": "UNCLEAR"},
    "out of service": {"IN_SERVICE_DEGRADED": "OUT_FAULT", "IN_SERVICE": "UNCLEAR"},
}

def _short(text, limit = 400):
    """Shortens a text. An error keeps its end, where the cause stands."""
    text = str(text).strip()
    if len(text) <= limit:
        return text
    if "error" in text[:120]:
        return "... " + text[-limit:]
    return text[:limit] + " ..."

def _is_name(value):
    """A Kubernetes node name: letters, digits and dashes, with dots inside."""
    if type(value) != "string" or value == "" or len(value) > 253:
        return False
    for i in range(len(value)):
        if value[i] not in NAME_CHARS and not (value[i] == "." and 0 < i and i < len(value) - 1):
            return False
    return True

def _refused(error):
    """Says whether an error is a refusal by Teleport or by the cluster's own access rules."""
    text = str(error).lower()
    return "forbidden" in text or "access denied" in text or "unauthorized" in text

def _pod(pod):
    row = {"namespace": pod.namespace, "name": pod.name, "state": pod.state, "ready": pod.ready, "restarts": pod.restarts}
    if pod.last_state:
        row["last_state"] = pod.last_state
    if pod.owner:
        row["owner"] = pod.owner
    return row

def _is_agent(pod):
    return pod.namespace in SYSTEM_NAMESPACES or pod.owner.startswith("DaemonSet/")

def _event(event):
    return {"type": event.type, "reason": event.reason, "message": event.message, "count": event.count, "last_seen": str(event.last_seen), "from": event.source}

# The tools. The agent module evaluates each tool on its own, so a tool cannot use the helpers and
# constants above: what it needs comes through param().

def read_unhealthy_pod_events():
    """Read the Kubernetes events of the pods on the node that are not healthy, the newest six of each, for at most four pods: why a container cannot start, why it is restarted, what killed it, whether an image could not be pulled or a volume not mounted. Use it when the facts list unhealthy pods and their state does not say why. Read-only. Returns ok and pods, each with its events; or ok False and error."""
    node = param("target", "node")
    listed = kubernetes.list_node_workload(node, maestro = {"use_result": True})
    if listed.is_err():
        text = str(listed.error)
        low = text.lower()
        return {"ok": False, "error": ("access denied: this identity may not read this. " if ("forbidden" in low or "access denied" in low or "unauthorized" in low) else "") + text[-400:]}
    out = []
    for pod in listed.unwrap().pods:
        if pod.healthy or len(out) >= param("limits", "pods_read_by_a_tool"):
            continue
        events = kubernetes.read_pod_events(pod.namespace, pod.name, on_node = node, limit = 6, maestro = {"use_result": True})
        if events.is_err():
            out.append({"pod": pod.namespace + "/" + pod.name, "state": pod.state, "error": str(events.error)[-300:]})
        else:
            out.append({
                "pod": pod.namespace + "/" + pod.name,
                "state": pod.state,
                "events": [{"type": e.type, "reason": e.reason, "message": e.message, "count": e.count, "last_seen": str(e.last_seen), "from": e.source} for e in events.unwrap().events],
            })
    return {"ok": True, "pods": out}

def read_unhealthy_pod_logs():
    """Read the end of the log of the pods on the node that are not healthy, for at most four pods: of a container that restarts, what its previous run wrote before it ended; otherwise what it writes now. Use it when a pod keeps restarting or fails and its events do not say why, to tell a fault of the workload (its own error message) from a fault of the node (a device, a mount, the network). Read-only. Returns ok and pods, each with container, previous and text; or ok False and error."""
    node = param("target", "node")
    listed = kubernetes.list_node_workload(node, maestro = {"use_result": True})
    if listed.is_err():
        text = str(listed.error)
        low = text.lower()
        return {"ok": False, "error": ("access denied: this identity may not read this. " if ("forbidden" in low or "access denied" in low or "unauthorized" in low) else "") + text[-400:]}
    out = []
    for pod in listed.unwrap().pods:
        if pod.healthy or len(out) >= param("limits", "pods_read_by_a_tool"):
            continue
        row = {"pod": pod.namespace + "/" + pod.name, "state": pod.state}
        log = None
        if pod.restarts > 0:
            log = kubernetes.read_pod_log_tail(pod.namespace, pod.name, previous = True, tail_lines = param("limits", "log_lines"), max_bytes = param("limits", "log_bytes"), on_node = node, maestro = {"use_result": True})
        if log == None or log.is_err():
            log = kubernetes.read_pod_log_tail(pod.namespace, pod.name, previous = False, tail_lines = param("limits", "log_lines"), max_bytes = param("limits", "log_bytes"), on_node = node, maestro = {"use_result": True})
        if log.is_err():
            row["error"] = str(log.error)[-300:]
        else:
            tail = log.unwrap()
            row["container"] = tail.container
            row["previous"] = tail.previous
            row["text"] = tail.text if tail.text else "(the container wrote nothing)"
        out.append(row)
    return {"ok": True, "pods": out}

def read_node_events():
    """Read the node's Kubernetes events, the newest thirty: when it became ready or not ready, restarts of the node, cordon and uncordon, evictions, pressure. The facts hold only the newest few. Use it to date a change of the node's state or to see what happened before it. Read-only. Returns ok and events; or ok False and error."""
    events = kubernetes.read_node_events(param("target", "node"), limit = 30, maestro = {"use_result": True})
    if events.is_err():
        text = str(events.error)
        low = text.lower()
        return {"ok": False, "error": ("access denied: this identity may not read this. " if ("forbidden" in low or "access denied" in low or "unauthorized" in low) else "") + text[-400:]}
    return {
        "ok": True,
        "events": [{"type": e.type, "reason": e.reason, "message": e.message, "count": e.count, "last_seen": str(e.last_seen), "from": e.source} for e in events.unwrap().events],
        "older_events_left_out": events.unwrap().truncated,
    }

def read_node_agents():
    """Read the state of the node's own agents: its DaemonSet pods and its pods in the system namespaces (network, proxy, device plugins, monitoring), healthy ones included. Use it when the node is out of service or misbehaves, to see whether an agent the node needs is missing or failing. Read-only. Returns ok and pods; or ok False and error."""
    listed = kubernetes.list_node_workload(param("target", "node"), maestro = {"use_result": True})
    if listed.is_err():
        text = str(listed.error)
        low = text.lower()
        return {"ok": False, "error": ("access denied: this identity may not read this. " if ("forbidden" in low or "access denied" in low or "unauthorized" in low) else "") + text[-400:]}
    out = []
    for pod in listed.unwrap().pods:
        if (pod.namespace in param("limits", "system_namespaces") or pod.owner.startswith("DaemonSet/")) and len(out) < 40:
            out.append({"namespace": pod.namespace, "name": pod.name, "state": pod.state, "ready": pod.ready, "restarts": pod.restarts, "last_state": pod.last_state, "owner": pod.owner})
    return {"ok": True, "pods": out}

def read_all_pods():
    """Read every pod scheduled on the node with its state, healthy ones included, at most sixty. Use it to say what runs on the node and what a fault or a drain of it affects. Read-only. Returns ok, pods as 'namespace/name: state, ready, restarts' and more_pods_left_out; or ok False and error."""
    listed = kubernetes.list_node_workload(param("target", "node"), maestro = {"use_result": True})
    if listed.is_err():
        text = str(listed.error)
        low = text.lower()
        return {"ok": False, "error": ("access denied: this identity may not read this. " if ("forbidden" in low or "access denied" in low or "unauthorized" in low) else "") + text[-400:]}
    pods = listed.unwrap().pods
    return {
        "ok": True,
        "pods": ["%s/%s: %s, ready %s, %d restarts" % (p.namespace, p.name, p.state, p.ready, p.restarts) for p in pods[:60]],
        "more_pods_left_out": len(pods) > 60 or listed.unwrap().truncated,
    }

def read_cluster_nodes():
    """Read the state of the cluster's nodes: for each whether it is ready and cordoned and which taints it holds, at most a hundred. Use it to see whether the node is the only one in its state or part of a wider event. Read-only. Returns ok, nodes and more_nodes_left_out; or ok False and error."""
    listed = kubernetes.list_node_details(maestro = {"use_result": True})
    if listed.is_err():
        text = str(listed.error)
        low = text.lower()
        return {"ok": False, "error": ("access denied: this identity may not read this. " if ("forbidden" in low or "access denied" in low or "unauthorized" in low) else "") + text[-400:]}
    nodes = listed.unwrap().nodes
    return {
        "ok": True,
        "nodes": [{"name": n.name, "ready": n.ready, "cordoned": n.unschedulable, "taints": [t.key for t in n.taints]} for n in nodes[:100]],
        "more_nodes_left_out": len(nodes) > 100,
    }

def _service(ready, cordoned, taints):
    """Says whether the node takes pods, from its ready condition, cordon and taints."""
    if ready == "":
        return "unknown: the node's ready condition could not be read"
    if ready != "True" or cordoned:
        return "out of service"
    for taint in taints:
        if taint["effect"] in ("NoSchedule", "NoExecute") and taint["key"] not in CONTROL_PLANE_TAINTS:
            return "out of service"
    return "in service"

def _contradicted(facts, verdict):
    """Returns the outcome the facts require in place of verdict and the reason, or an empty outcome when they agree."""
    if facts["ready"] == "Unknown" and verdict in ("OUT_FAULT", "OUT_PLANNED", "OUT_RECOVERED"):
        return "UNREACHABLE", "The node's ready condition is Unknown: it does not report, which the outcome %s contradicts." % verdict
    by_service = CORRECTED.get(facts["service"], {}).get(verdict)
    if by_service:
        return by_service, "The node is %s, which the outcome %s contradicts." % (facts["service"], verdict)
    agents = facts["pods"].get("unhealthy_agents_of_the_node", [])
    if agents and verdict == "IN_SERVICE":
        return "IN_SERVICE_DEGRADED", "An agent of the node is unhealthy (%s), which the outcome IN_SERVICE contradicts." % agents[0]
    if verdict != "OUT_PLANNED":
        return "", ""
    if agents:
        return "OUT_FAULT", "An agent of the node is unhealthy (%s), which the outcome OUT_PLANNED contradicts." % agents[0]
    off = [c for c in facts["conditions"] if "reason" in c]
    if "went_not_ready" in facts and facts["ready"] == "True" and not off:
        return "OUT_RECOVERED", "The events show that the node was not ready at %s, which the outcome OUT_PLANNED contradicts." % facts["went_not_ready"]["last_seen"]
    return "", ""

def _baseline(node, detail, cluster, peers, reads):
    facts = {
        "read_at": str(time.now()),
        "ready": detail.ready,
        "ready_reason": detail.ready_reason,
        "cordoned": detail.unschedulable,
        "taints": [{"key": t.key, "value": t.value, "effect": t.effect} for t in detail.taints],
        "service": "",
        "conditions": [],
        "labels": dict(detail.labels),
        "pods": {},
        "events": [],
        "cluster_nodes": peers,
        "could_not_read": [],
    }
    if detail.gpu_capacity > 0:
        facts["gpus"] = {"on_the_node": detail.gpu_capacity, "allocatable": detail.gpu_allocatable}
    facts["service"] = _service(facts["ready"], facts["cordoned"], facts["taints"])

    got = kubernetes.get_node(cluster, node, maestro = {"use_result": True})
    if got.is_err():
        reads.append({"read": "the node's conditions", "error": _short(got.error, 200)})
        facts["could_not_read"].append("conditions: " + _short(got.error, 200))
    else:
        reads.append({"read": "the node's conditions", "ok": True})
        for c in got.unwrap().conditions:
            # Ready is good when True; every other condition reports a problem when True.
            row = {"type": c.type, "status": c.status, "since": c.last_transition_time}
            if (c.type == "Ready") != (c.status == "True"):
                row["reason"] = c.reason
                row["message"] = _short(c.message, 200)
            facts["conditions"].append(row)

    listed = kubernetes.list_node_workload(node, maestro = {"use_result": True})
    if listed.is_err():
        reads.append({"read": "the pods on the node", "error": _short(listed.error, 200)})
        facts["could_not_read"].append("pods: " + _short(listed.error, 200))
    else:
        reads.append({"read": "the pods on the node", "ok": True})
        pods = listed.unwrap().pods
        unhealthy = [p for p in pods if not p.healthy]
        by_namespace = {}
        for p in pods:
            by_namespace[p.namespace] = by_namespace.get(p.namespace, 0) + 1
        facts["pods"] = {
            "total": len(pods),
            "healthy": len(pods) - len(unhealthy),
            "unhealthy": [_pod(p) for p in unhealthy[:MAX_UNHEALTHY_IN_FACTS]],
            "unhealthy_agents_of_the_node": [p.namespace + "/" + p.name for p in unhealthy if _is_agent(p)][:MAX_UNHEALTHY_IN_FACTS],
            "restarted": ["%s/%s: %d restarts, %s" % (p.namespace, p.name, p.restarts, p.last_state) for p in pods if p.healthy and p.restarts > 0][:MAX_UNHEALTHY_IN_FACTS],
            "by_namespace": by_namespace,
        }
        if len(unhealthy) > MAX_UNHEALTHY_IN_FACTS or listed.unwrap().truncated:
            facts["pods"]["more_left_out"] = True

    events = kubernetes.read_node_events(node, limit = MAX_EVENTS_IN_FACTS, maestro = {"use_result": True})
    if events.is_err():
        reads.append({"read": "the node's events", "error": _short(events.error, 200)})
        facts["could_not_read"].append("events: " + _short(events.error, 200))
    else:
        reads.append({"read": "the node's events", "ok": True})
        facts["events"] = [_event(e) for e in events.unwrap().events]
        # Kubernetes keeps events for about an hour, so this is a recent time. The events come newest first.
        gone = [e for e in events.unwrap().events if e.reason in NOT_READY_REASONS]
        if gone:
            facts["went_not_ready"] = {"last_seen": str(gone[0].last_seen), "event": gone[0].reason + ": " + _short(gone[0].message, 160)}
    return facts

def _prompt(node, cluster, question, facts, extra_reads):
    return "\n".join([
        "You answer an operator's question about one node of a Kubernetes cluster. You can only read: no tool changes anything.",
        "",
        "Node: %s. Cluster: %s." % (node, cluster),
        ("The operator's question: " + question) if question else "The operator asked no question of their own. Give the standard answer: whether the node is in service, why it is in its state and since when, what runs on it, and whether anything is wrong with it.",
        "",
        "Read a moment ago from the cluster (JSON; read_at is the time of the reads, so compare every other time with it before you call something recent; could_not_read lists what failed; a condition carries its reason only when it is not as it should be):",
        json.encode(facts),
        "",
        "How to work:",
        "1. Start from the facts. If they answer the question, conclude at once, without a further read.",
        "2. If they leave open why the node is in its state, or whether something is wrong with it, read more: one tool at a time, each chosen from what the facts and the earlier reads show. Take the read that can confirm or rule out the most likely cause first. Do not repeat a read.",
        "3. You may spend at most %d reads. Stop as soon as the evidence is enough." % extra_reads,
        "4. Whether the node is in service is not yours to judge: the fact 'service' says it, from the ready condition, the cordon and the taints. IN_SERVICE and IN_SERVICE_DEGRADED are only for a node that is in service; OUT_PLANNED, OUT_FAULT and OUT_RECOVERED only for one that is out of service.",
        "5. An unhealthy pod is a sign, not a verdict. Do not decide whose problem it is from its state alone: read its events or its log first (one read covers all unhealthy pods of the node). A pod that fails because of its own command, configuration or image name is a problem of that workload, and the node is healthy. An unhealthy agent of the node (unhealthy_agents_of_the_node) is a problem of the node whatever makes it fail, because the node does its work through its agents. A pressure condition, missing GPUs, or pods that fail because of a device, a mount or the network of the node are problems of the node as well.",
        "6. A node whose ready condition is Unknown does not report: rule 8 applies and none of the following. For every other node that is out of service: a cordon or a taint says that it is out, not why, so go through these three in order and take the first that holds. (a) A fault that is still there: the ready condition is False, another condition is not as it should be, a pressure taint is set, or unhealthy_agents_of_the_node is not empty: OUT_FAULT, and read the agent's events or log so that the answer says why it fails. (b) went_not_ready is in the facts and the node is ready again: OUT_RECOVERED, see rule 7. (c) Neither: OUT_PLANNED; say that Kubernetes does not record who cordoned it or why, unless a taint or a label names the reason. Do not judge whether planned work is finished.",
        "7. OUT_RECOVERED needs both: the events show a time in which the node was not ready or did not report (went_not_ready), and that is over: it is ready, no condition reports a problem and none of its own agents is unhealthy. Say when it was not ready, since when it is ready again, and that Kubernetes does not record whether that was part of planned work.",
        "8. A read that fails with 'access denied' or 'forbidden' means this identity may not read it: choose NOT_ALLOWED and say so. A ready condition of Unknown means the node stopped reporting, whatever taints it holds: choose UNREACHABLE, and say since when and what the events show.",
        "",
        "Conclude with choose(CHOICE, DESCRIPTION). DESCRIPTION is the answer the operator reads: at most six short sentences in plain words,",
        "covering the state and the reason, since when, what runs on the node, what the further reads showed, and what could not be determined.",
        "Leave out what is empty or does not apply. Name every failing pod as namespace/name and say in a few words why it fails.",
        "Use only the facts above and the tool outputs. Do not suggest commands, and do not say or imply that you changed anything.",
    ])

def kube_node_lookup(node, question = ""):
    """Look up one Kubernetes node: whether it is in service, why it is in its state, and what the evidence says.

    Args:
        node: string, The node's name in the cluster. Example: worker-07
        question: string, Optional. What you want to know, in your own words; leave empty for the standard answer. Example: Why is it cordoned, and is anything wrong with it?

    Returns:
        dict: The outcome (verdict), a short answer, the facts read and what each read returned.
    """
    node = str(node).strip()
    question = str(question or "").strip()

    if not _is_name(node):
        return {
            "node": node,
            "verdict": "REFUSED",
            "answer": "A node name may hold letters, digits, dashes and dots only, so nothing was read.",
            "reads": [],
        }

    reads = []
    listed = kubernetes.list_node_details(label_keys = LABEL_KEYS, maestro = {"use_result": True})
    if listed.is_err():
        reads.append({"read": "the cluster's nodes", "error": _short(listed.error, 300)})
        return {
            "node": node,
            "verdict": "NOT_ALLOWED" if _refused(listed.error) else "UNREACHABLE",
            "answer": ("This identity may not read the cluster's nodes, so nothing was read: " if _refused(listed.error) else "The cluster did not answer, so nothing was read: ") + _short(listed.error, 300),
            "reads": reads,
        }
    reads.append({"read": "the cluster's nodes", "ok": True})
    cluster = listed.unwrap().cluster
    detail = None
    peers = {"total": 0, "not_ready": 0, "cordoned": 0}
    for candidate in listed.unwrap().nodes:
        peers["total"] += 1
        if candidate.ready != "True":
            peers["not_ready"] += 1
        if candidate.unschedulable:
            peers["cordoned"] += 1
        if candidate.name == node:
            detail = candidate
    if detail == None:
        return {
            "node": node,
            "cluster": cluster,
            "verdict": "REFUSED",
            "answer": "No node named %s is in cluster %s (%d nodes), so nothing else was read." % (node, cluster, peers["total"]),
            "reads": reads,
        }

    facts = _baseline(node, detail, cluster, peers, reads)

    tools = [read_unhealthy_pod_events, read_unhealthy_pod_logs, read_node_events, read_node_agents, read_all_pods, read_cluster_nodes]
    names = ["read_unhealthy_pod_events", "read_unhealthy_pod_logs", "read_node_events", "read_node_agents", "read_all_pods", "read_cluster_nodes"]

    wrapped = agent.execute(
        _prompt(node, cluster, question, facts, EXTRA_READS),
        OUTCOMES,
        tools,
        {
            "target": {"node": node},
            "limits": {"pods_read_by_a_tool": PODS_READ_BY_A_TOOL, "log_lines": LOG_LINES, "log_bytes": LOG_BYTES, "system_namespaces": SYSTEM_NAMESPACES},
        },
        label = "kube-node-lookup",
        debug_metadata = {"node": node, "cluster": cluster},
        maestro = {"use_result": True},
    )
    if wrapped.is_err():
        verdict = "ERROR"
        answer = "The node was read, but the agent could not run: " + _short(wrapped.error)
        agent_summary = {}
    else:
        result = wrapped.unwrap()
        verdict = result.choice
        answer = result.description
        agent_summary = {"iterations": result.iterations_to_choice, "errors": result.total_errors, "max_iterations_reached": result.max_iterations_reached}
        corrected, because = _contradicted(facts, verdict)
        if corrected:
            agent_summary["chose"] = verdict
            agent_summary["corrected_because"] = because
            verdict = corrected
            # the answer was written for the agent's own choice: say so where the operator reads it
            answer = answer + " [Checked by the program: " + because + " The outcome is " + corrected + ".]"

    return {
        "node": node,
        "cluster": cluster,
        "verdict": verdict,
        "answer": answer,
        "facts": facts,
        "reads": reads,
        "agent": agent_summary,
        "tools_offered": names,
    }

register_workflow(kube_node_lookup)
