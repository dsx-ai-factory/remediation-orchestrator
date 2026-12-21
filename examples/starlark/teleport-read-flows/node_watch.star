# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Wait for a condition, then report: a read-only flow through Teleport.
#
# The operator describes, in one text, one or more conditions on nodes, jobs, reservations or
# services. The model reads the text once and turns it into a plan made of the fixed checks
# below. The program validates the plan, repeats the checks at a fixed interval until they hold
# or the time is up, and the model writes the report from what the checks recorded.
#
# The model never runs anything: it only maps the text to the catalog and words the report. Every
# name in the plan (node, job, reservation, service) must appear word for word in the operator's
# text, every node must be in the node registry, and every command goes through Teleport with
# the identity named below, whose role allows one login without sudo, bound to the Slurm login
# node and the nodes of the plan.

TELEPORT_IDENTITY = "readonly"  # a name under [modules.ssh.teleport.identities]
READ_TIMEOUT = "2m"
READ_ATTEMPTS = 2

# The bounds of a watch. A deployment overrides any of them with a dict stored under
# kv collection "teleport_read_flows", key "watch_settings".
SETTINGS = {
    "check_every_seconds": 60,  # when the text names no interval
    "stop_after_seconds": 6 * 3600,  # when the text names no limit
    "min_check_every_seconds": 30,  # a shorter interval asked in the text is raised to this
    "max_stop_after_seconds": 24 * 3600,  # a longer limit asked in the text is cut to this
    "max_checks": 8,
    "max_nodes": 4,
}

EXAMPLES = [
    "Tell me when gpu-node-07 is drained and has no jobs left. Check every 2 minutes, stop after 6 hours.",
    "gpu-node-12 is coming back from maintenance. Let me know once it is back in service, reservation maint-gpu12 is gone from it, and job 884213 has started. Give it 12 hours.",
]

NODE_STATES = ["drained", "draining", "idle", "allocated", "down", "up", "in_service"]
JOB_STATES = ["started", "running", "finished"]
RESERVATION_STATES = ["gone_from_node", "on_node"]
OUT_OF_SERVICE_FLAGS = ["DRAIN", "DRAINED", "DRAINING", "DOWN", "FAIL", "FAILING", "MAINTENANCE", "NOT_RESPONDING", "POWERED_DOWN", "POWERING_DOWN", "REBOOT_REQUESTED", "FUTURE", "INVALID_REG"]
BUSY_FLAGS = ["ALLOCATED", "MIXED", "COMPLETING"]
FINISHED_JOB_STATES = ["COMPLETED", "FAILED", "CANCELLED", "TIMEOUT", "NODE_FAIL", "OUT_OF_MEMORY", "PREEMPTED", "DEADLINE", "BOOT_FAIL"]
NAME_CHARS = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-"

# A sentence or clause that opens with one of these asks for a change. This flow makes none, so
# such a text is refused before the model is asked, instead of watching for something that nobody
# will do.
CHANGE_VERBS = ["drain", "undrain", "resume", "reboot", "restart", "power", "cancel", "kill", "fix", "repair", "reset", "delete", "remove", "reimage", "upgrade", "cordon", "uncordon"]

def _short(text, limit = 300):
    """Shortens a text. An error keeps its end, where the cause stands."""
    text = str(text).strip()
    if len(text) <= limit:
        return text
    if "error" in text[:120]:
        return "... " + text[-limit:]
    return text[:limit] + " ..."

def _settings():
    settings = dict(SETTINGS)
    stored = kv.get("teleport_read_flows", "watch_settings", maestro = {"use_result": True})
    if stored.is_ok() and stored.unwrap().found and type(stored.unwrap().value) == "dict":
        for key, value in stored.unwrap().value.items():
            # A number read back from the store may come as a float.
            if key in settings and type(value) in ("int", "float") and value >= 1:
                settings[key] = int(value)
    return settings

def _is_name(value):
    """A name the program will put into a command: letters, digits, dash, underscore, dot inside."""
    if type(value) != "string" or value == "" or len(value) > 64:
        return False
    for i in range(len(value)):
        if value[i] not in NAME_CHARS and not (value[i] in ".@" and 0 < i and i < len(value) - 1):
            return False
    return True

def _appears(text, value):
    """True when value stands in text as a whole word: not as a part of a longer name."""
    start = 0
    for _ in range(len(text) + 1):
        at = text.find(value, start)
        if at < 0:
            return False
        before = text[at - 1] if at > 0 else " "
        end = at + len(value)
        after = text[end] if end < len(text) else " "
        after_next = text[end + 1] if end + 1 < len(text) else " "
        inside_longer = before in NAME_CHARS or after in NAME_CHARS or (after == "." and after_next in NAME_CHARS)
        if not inside_longer:
            return True
        start = at + 1
    return False

def _asked_change(text):
    """Returns the verb when a sentence or clause of the text opens with a request to change something, else ""."""
    lowered = text.lower()
    for mark in [".", "!", "?", ";", "\n", ",", " and ", " then "]:
        lowered = lowered.replace(mark, "|")
    for clause in lowered.split("|"):
        words = clause.strip().split(" ")
        if words and words[0] == "please":
            words = words[1:]
        if words and words[0] in CHANGE_VERBS:
            return words[0]
    return ""

def _plan_prompt(text):
    return "\n".join([
        "You turn an operator's request to wait for something on a compute cluster into a plan of fixed checks. Answer with one JSON object and nothing else.",
        "",
        "The checks you may use, and only these:",
        '  {"kind": "node_state", "node": NAME, "is": one of %s}' % json.encode(NODE_STATES),
        "      drained = marked to drain and running nothing; draining = marked to drain and still running jobs; in_service = taking or ready to take jobs, with no drain, down or maintenance mark; up = not down.",
        '  {"kind": "node_has_no_jobs", "node": NAME}   no job is running on the node',
        '  {"kind": "job_state", "job": ID, "is": one of %s}   started = running or already finished' % json.encode(JOB_STATES),
        '  {"kind": "reservation", "node": NAME, "reservation": NAME, "is": one of %s}' % json.encode(RESERVATION_STATES),
        '  {"kind": "service_active", "node": NAME, "service": NAME}   the systemd service on the node is active',
        '  {"kind": "node_reachable", "node": NAME}   the node answers a command',
        "",
        "The JSON object:",
        '  {"understood": true or false,',
        '   "mode": "all" or "any",            "all" unless the operator clearly wants the first of several conditions',
        '   "check_every_seconds": integer or null,   only if the operator names an interval',
        '   "stop_after_seconds": integer or null,    only if the operator names a limit',
        '   "checks": [ ... ],',
        '   "asks_for_a_change": true or false,   true if the operator asks to do anything besides waiting and reporting',
        '   "not_understood": ""               what in the request you could not express with the checks above, in one sentence, else ""}',
        "",
        "Rules: copy every node, job, reservation and service name exactly as the operator wrote it; never invent or complete a name.",
        "This flow only watches and reports. It never drains, resumes, reboots, restarts, cancels or changes anything, and nobody else will do it because of this request.",
        "So if the operator asks for an action as well (\"drain it and tell me when ...\", \"... then resume it\"), set asks_for_a_change to true: do not turn the action into a condition to wait for.",
        "Do not add a check the operator did not ask for. If a condition needs something outside the checks above (an order of events, a count, a metric), set understood to false and say which part in not_understood.",
        "",
        "The operator's request:",
        text,
    ])

def _parse_json(answer):
    answer = str(answer).strip()
    first = answer.find("{")
    last = answer.rfind("}")
    if first < 0 or last <= first:
        return None
    return json.decode(answer[first:last + 1], None)

def _refusal(text, why):
    return {
        "outcome": "REFUSED",
        "report": why + " Nothing was read and nothing is being watched. Texts that work: " + " | ".join(EXAMPLES),
        "request": text,
    }

def _validate_plan(text, raw, settings, cluster):
    """Returns (plan, "") or (None, why). The plan holds only values this function has checked."""
    if type(raw) != "dict":
        return None, "The request could not be turned into a plan."
    if raw.get("asks_for_a_change") == True:
        return None, "The request asks for a change as well. This flow only watches and reports; it changes nothing."
    if raw.get("understood") != True:
        return None, "The request could not be turned into checks: " + _short(raw.get("not_understood") or "no reason given", 240)
    checks_in = raw.get("checks")
    if type(checks_in) != "list" or len(checks_in) == 0:
        return None, "The request names no condition this flow can check."
    if len(checks_in) > settings["max_checks"]:
        return None, "The request holds %d conditions; one watch takes at most %d." % (len(checks_in), settings["max_checks"])
    mode = raw.get("mode")
    if mode not in ("all", "any"):
        mode = "all"

    checks = []
    nodes = []
    for item in checks_in:
        if type(item) != "dict":
            return None, "The plan holds an entry that is not a check."
        kind = item.get("kind")
        check = {"kind": kind}
        wanted = {
            "node_state": ["node"],
            "node_has_no_jobs": ["node"],
            "job_state": ["job"],
            "reservation": ["node", "reservation"],
            "service_active": ["node", "service"],
            "node_reachable": ["node"],
        }.get(kind)
        if wanted == None:
            return None, "The plan holds a check this flow does not have: %s." % _short(kind, 40)
        for field in wanted:
            value = item.get(field)
            if type(value) == "int":
                value = str(value)
            if not _is_name(value):
                return None, "The %s of a condition is missing or is not a plain name." % field
            if not _appears(text, value):
                return None, "The plan names %s %s, which is not in your text word for word." % (field, value)
            check[field] = value
        if kind == "job_state" and not check["job"].isdigit():
            return None, "Job %s is not a job number." % check["job"]
        allowed = {"node_state": NODE_STATES, "job_state": JOB_STATES, "reservation": RESERVATION_STATES}.get(kind)
        if allowed != None:
            if item.get("is") not in allowed:
                return None, "The plan asks for a state this flow cannot check: %s." % _short(item.get("is"), 40)
            check["is"] = item.get("is")
        if "node" in check and check["node"] not in nodes:
            known = noderegistry.get_node_by_hostname(cluster, check["node"], maestro = {"use_result": True})
            if known.is_err() or known.unwrap() == None:
                return None, "No node named %s is in the node registry of cluster %s." % (check["node"], cluster)
            nodes.append(check["node"])
        checks.append(check)
    if len(nodes) > settings["max_nodes"]:
        return None, "The request covers %d nodes; one watch takes at most %d." % (len(nodes), settings["max_nodes"])

    notes = []
    every = raw.get("check_every_seconds")
    if type(every) != "int" or every <= 0:
        every = settings["check_every_seconds"]
    elif every < settings["min_check_every_seconds"]:
        notes.append("The interval you asked for (%d s) is shorter than allowed; checking every %d s." % (every, settings["min_check_every_seconds"]))
        every = settings["min_check_every_seconds"]
    limit = raw.get("stop_after_seconds")
    if type(limit) != "int" or limit <= 0:
        limit = settings["stop_after_seconds"]
    elif limit > settings["max_stop_after_seconds"]:
        notes.append("The limit you asked for (%d s) is longer than allowed; stopping after %d s." % (limit, settings["max_stop_after_seconds"]))
        limit = settings["max_stop_after_seconds"]
    return {"mode": mode, "checks": checks, "nodes": nodes, "check_every_seconds": every, "stop_after_seconds": limit, "notes": notes}, ""

def _read(host, command, state):
    """One read through Teleport, once per poll for the same host and command."""
    key = host + "\n" + command
    if key in state["cache"]:
        return state["cache"][key]
    r = ssh.execute(
        host,
        command,
        maximum_attempts = READ_ATTEMPTS,
        activity_timeout = READ_TIMEOUT,
        teleport_identity = TELEPORT_IDENTITY,
        allowed_hosts = state["bound"],
        maestro = {"use_result": True},
    )
    if r.is_err():
        if "access denied by Teleport" in str(r.error):
            out = {"ok": False, "exit_code": -1, "stdout": "", "stderr": "", "denied": True, "error": "access denied by Teleport: the identity %s is not allowed on %s" % (TELEPORT_IDENTITY, host)}
        else:
            out = {"ok": False, "exit_code": -1, "stdout": "", "stderr": "", "error": _short(r.error)}
        state["reads"].append({"host": host, "command": command, "error": out["error"]})
    else:
        v = r.unwrap()
        out = {"ok": True, "exit_code": v.exit_code, "stdout": v.stdout, "stderr": v.stderr, "error": ""}
        state["reads"].append({"host": host, "command": command, "exit_code": v.exit_code, "teleport_session_id": v.teleport_session_id})
    state["cache"][key] = out
    return out

def _failed(r):
    return r["error"] or _short(r["stdout"] + r["stderr"], 160) or "no answer"

def _as_list(value):
    if value == None or value == "":
        return []
    if type(value) == "list":
        return [str(v) for v in value]
    return [str(value)]

def _node(node, state):
    r = _read(state["login"], "scontrol show node %s --json" % node, state)
    parsed = json.decode(r["stdout"], None) if r["ok"] and r["exit_code"] == 0 else None
    nodes = parsed.get("nodes", []) if type(parsed) == "dict" else []
    if len(nodes) != 1:
        return None, _failed(r)
    return {"state": [s.upper() for s in _as_list(nodes[0].get("state"))], "reservations": _as_list(nodes[0].get("reservation"))}, ""

def _jobs_on(node, state):
    r = _read(state["login"], 'squeue -h -w %s -o "%%i|%%u|%%T|%%M|%%j|%%R"' % node, state)
    if not r["ok"] or r["exit_code"] != 0:
        return None, _failed(r)
    jobs = []
    for line in r["stdout"].splitlines():
        fields = [f.strip() for f in line.split("|")]
        if len(fields) >= 3 and fields[0]:
            jobs.append({"id": fields[0], "state": fields[2].upper()})
    return jobs, ""

def _job(job, state):
    r = _read(state["login"], 'squeue -h -j %s -o "%%i|%%u|%%T|%%M|%%j|%%R"' % job, state)
    if r["ok"] and r["exit_code"] == 0:
        for line in r["stdout"].splitlines():
            fields = [f.strip() for f in line.split("|")]
            if len(fields) >= 3 and fields[0] == job:
                return fields[2].upper(), ""
    elif not r["ok"]:
        return None, _failed(r)

    # Not in the queue any more: the accounting record says how it ended.
    r = _read(state["login"], "sacct -j %s -n -P -o JobID,State,End" % job, state)
    if not r["ok"] or r["exit_code"] != 0:
        return None, _failed(r)
    for line in r["stdout"].splitlines():
        fields = [f.strip() for f in line.split("|")]
        if len(fields) >= 2 and fields[0] == job:
            return fields[1].upper().split(" ")[0], ""
    return None, "job %s is neither in the queue nor in the accounting records" % job

def _check(check, state):
    """Evaluates one check. Returns {"met": True, False or None for unknown, "evidence": text}."""
    kind = check["kind"]
    if kind == "node_state" or kind == "reservation":
        info, why = _node(check["node"], state)
        if info == None:
            return {"met": None, "evidence": "could not read the state of %s: %s" % (check["node"], why)}
        flags = info["state"]
        shown = "%s is %s" % (check["node"], "+".join(flags))
        if kind == "reservation":
            on_node = check["reservation"] in info["reservations"]
            shown = "%s is %s reservation %s" % (check["node"], "in" if on_node else "not in", check["reservation"])
            return {"met": on_node == (check["is"] == "on_node"), "evidence": shown}
        busy = len([f for f in flags if f in BUSY_FLAGS]) > 0
        draining = "DRAIN" in flags or "DRAINING" in flags or "DRAINED" in flags
        down = "DOWN" in flags or "NOT_RESPONDING" in flags
        want = check["is"]
        if want == "drained":
            met = draining and not busy
        elif want == "draining":
            met = draining and busy
        elif want == "idle":
            met = "IDLE" in flags
        elif want == "allocated":
            met = "ALLOCATED" in flags or "MIXED" in flags
        elif want == "down":
            met = down
        elif want == "up":
            met = not down
        else:
            met = ("IDLE" in flags or busy) and len([f for f in flags if f in OUT_OF_SERVICE_FLAGS]) == 0
        return {"met": met, "evidence": shown}
    if kind == "node_has_no_jobs":
        jobs, why = _jobs_on(check["node"], state)
        if jobs == None:
            return {"met": None, "evidence": "could not read the jobs on %s: %s" % (check["node"], why)}
        running = [j["id"] + " " + j["state"] for j in jobs if j["state"] != "PENDING"]
        if running:
            return {"met": False, "evidence": "%s still runs %s" % (check["node"], ", ".join(running[:5]))}
        return {"met": True, "evidence": "no job runs on %s" % check["node"]}
    if kind == "job_state":
        job_state, why = _job(check["job"], state)
        if job_state == None:
            return {"met": None, "evidence": "could not read job %s: %s" % (check["job"], why)}
        finished = job_state in FINISHED_JOB_STATES
        running = job_state in ("RUNNING", "COMPLETING")
        met = {"started": running or finished, "running": running, "finished": finished}[check["is"]]
        return {"met": met, "evidence": "job %s is %s" % (check["job"], job_state)}
    if kind == "service_active":
        r = _read(check["node"], "systemctl is-active %s" % check["service"], state)
        if not r["ok"]:
            return {"met": None, "evidence": "could not reach %s: %s" % (check["node"], _failed(r))}
        answer = r["stdout"].strip().splitlines()[0] if r["stdout"].strip() else "no answer"
        return {"met": r["exit_code"] == 0 and answer == "active", "evidence": "%s on %s is %s" % (check["service"], check["node"], answer)}
    r = _read(check["node"], "uptime", state)
    if not r["ok"]:
        if r.get("denied"):
            return {"met": None, "evidence": "could not reach %s: %s" % (check["node"], _failed(r))}
        return {"met": False, "evidence": "%s does not answer" % check["node"]}
    return {"met": r["exit_code"] == 0, "evidence": "%s answers" % check["node"]}

def _describe(check):
    kind = check["kind"]
    if kind == "node_state":
        return "node %s is %s" % (check["node"], check["is"].replace("_", " "))
    if kind == "node_has_no_jobs":
        return "no job runs on node %s" % check["node"]
    if kind == "job_state":
        return "job %s has %s" % (check["job"], check["is"]) if check["is"] != "running" else "job %s is running" % check["job"]
    if kind == "reservation":
        return "reservation %s is %s node %s" % (check["reservation"], "gone from" if check["is"] == "gone_from_node" else "on", check["node"])
    if kind == "service_active":
        return "service %s on node %s is active" % (check["service"], check["node"])
    return "node %s answers" % check["node"]

def _report(text, plan, outcome, results, timeline, polls, waited):
    facts = {
        "request": text,
        "outcome": outcome,
        "conditions": [{"condition": _describe(c), "met": r["met"], "last_seen": r["evidence"]} for c, r in zip(plan["checks"], results)],
        "needs": "all of them" if plan["mode"] == "all" else "any one of them",
        "checks_done": polls,
        "waited_seconds": waited,
        "limit_seconds": plan["stop_after_seconds"],
        "changes_seen": timeline[-30:],
    }
    rules = []
    if plan["notes"]:
        # A note is a limit this watch applied (an interval or a stop time it had to clamp). Without one the
        # report gets neither the field nor the rule, so the model has nothing to remark on.
        facts["notes"] = plan["notes"]
        rules = ["Repeat each note of notes in one sentence."]
    fixed = "%s after %d s and %d rounds of checks. " % ({"MET": "Met", "TIMED_OUT": "Not met within the limit", "CANNOT_CHECK": "Stopped: a check cannot be made"}[outcome], waited, polls)
    fixed += "; ".join(["%s: %s (%s)" % (c["condition"], {True: "yes", False: "no", None: "unknown"}[c["met"]], c["last_seen"]) for c in facts["conditions"]]) + "."
    prompt = "\n".join([
        "Write the report an operator gets at the end of a watch they asked for. Plain words, at most six short sentences, no lists, no headings.",
        "Start with the outcome. Say what each condition looked like at the end and, from changes_seen, when each one turned.",
        "An entry of round 1 in changes_seen is how things stood when the watch began, not a change. When any one condition was enough, say which one held.",
    ] + rules + [
        "Use only the facts below (JSON). Times are UTC. Do not suggest commands or next steps the facts do not support.",
        json.encode(facts),
    ])
    written = llm.chat(prompt, maestro = {"use_result": True})
    if written.is_err() or str(written.unwrap()).strip() == "":
        return fixed, fixed
    return str(written.unwrap()).strip(), fixed

def node_watch(conditions):
    """Wait until what you describe holds, then report. Reads only, through Teleport.

    Args:
        conditions: string, One or more conditions in your own words. Name each node, job and reservation exactly; say how often to check and when to give up if the defaults (every minute, six hours) do not fit. Example: Tell me when gpu-node-07 is drained and has no jobs left. Check every 2 minutes, stop after 6 hours. Example: gpu-node-12 is coming back from maintenance. Let me know once it is back in service, reservation maint-gpu12 is gone from it, and job 884213 has started. Give it 12 hours.

    Returns:
        dict: The outcome (MET, TIMED_OUT, CANNOT_CHECK or REFUSED), the report, the plan and what every check saw.
    """
    text = str(conditions or "").strip()
    if len(text) < 8 or len(text) > 1200:
        return _refusal(text, "The text is empty or too long (at most 1200 characters).")
    verb = _asked_change(text)
    if verb:
        return _refusal(text, "The request asks to %s something. This flow only watches and reports; it changes nothing." % verb)
    settings = _settings()
    cluster = slurm.get_cluster_id()

    answer = llm.chat(_plan_prompt(text), maestro = {"use_result": True})
    if answer.is_err():
        return _refusal(text, "The model could not be asked: " + _short(answer.error, 200) + ".")
    plan, why = _validate_plan(text, _parse_json(answer.unwrap()), settings, cluster)
    if plan == None:
        return _refusal(text, why)

    # The checks ask Slurm directly, so there is no need to wait for the orchestrator's own Slurm sync.
    found = slurm.get_scontrol_node(wait_for_sync = False, maestro = {"use_result": True})
    if found.is_err() or found.unwrap() == None:
        return {
            "outcome": "CANNOT_CHECK",
            "report": "No Slurm head node of cluster %s could be reached, so nothing is being watched: %s" % (cluster, _short(found.error, 200) if found.is_err() else "none is registered"),
            "request": text,
        }
    login = found.unwrap().hostname
    state = {"login": login, "bound": [login] + plan["nodes"], "reads": [], "cache": {}}
    started = time.now().unix
    timeline = []
    previous = [None for _ in plan["checks"]]
    results = []
    outcome = "TIMED_OUT"
    polls = 0
    print("watching: " + "; ".join([_describe(c) for c in plan["checks"]]) + " (%s, every %d s, at most %d s)" % (plan["mode"], plan["check_every_seconds"], plan["stop_after_seconds"]))

    for _ in range(plan["stop_after_seconds"] // plan["check_every_seconds"] + 2):
        polls += 1
        state["cache"] = {}
        state["reads"] = []
        results = [_check(c, state) for c in plan["checks"]]
        now = time.now()
        for i, result in enumerate(results):
            if previous[i] == None or previous[i]["met"] != result["met"] or previous[i]["evidence"] != result["evidence"]:
                timeline.append({"at": str(now), "round": polls, "condition": _describe(plan["checks"][i]), "met": result["met"], "seen": result["evidence"]})
                print("round %d: %s -> %s (%s)" % (polls, _describe(plan["checks"][i]), {True: "yes", False: "no", None: "unknown"}[result["met"]], result["evidence"]))
        previous = results
        met = [r["met"] == True for r in results]
        if (plan["mode"] == "all" and all(met)) or (plan["mode"] == "any" and any(met)):
            outcome = "MET"
            break
        if len([read for read in state["reads"] if "access denied by Teleport" in read.get("error", "")]) > 0:
            # Teleport refuses this identity on that host: waiting will not change it.
            outcome = "CANNOT_CHECK"
            break
        if now.unix - started + plan["check_every_seconds"] > plan["stop_after_seconds"]:
            break
        sleep("%ds" % plan["check_every_seconds"])

    waited = time.now().unix - started
    report, fixed = _report(text, plan, outcome, results, timeline, polls, waited)
    return {
        "outcome": outcome,
        "report": report,
        "summary": fixed,
        "request": text,
        "plan": {"needs": plan["mode"], "conditions": [_describe(c) for c in plan["checks"]], "check_every_seconds": plan["check_every_seconds"], "stop_after_seconds": plan["stop_after_seconds"], "notes": plan["notes"]},
        "conditions": [{"condition": _describe(c), "met": r["met"], "last_seen": r["evidence"]} for c, r in zip(plan["checks"], results)],
        "rounds": polls,
        "waited_seconds": waited,
        "changes": timeline[-60:],
        "last_round_reads": state["reads"],
        "teleport_identity": TELEPORT_IDENTITY,
        "bound_hosts": state["bound"],
    }

register_workflow(node_watch)
