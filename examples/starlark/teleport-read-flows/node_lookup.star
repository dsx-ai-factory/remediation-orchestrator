# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Look up a node: a read-only flow through Teleport.
#
# The program first reads what a node page would show: the node's Slurm state and reason, who set
# it and when, the jobs on it, its reservations, the cluster manager's device record with the power
# state, and the orchestrator's own record of it. Then the agent picks further reads from a fixed
# catalog, one at a time, depending on what the earlier reads showed, and returns one of the
# outcome options below with a short answer.
#
# Every command goes through Teleport with the identity named below. Its Teleport role allows one
# login without sudo, so nothing this program runs can change a host. Every call is bound to two
# hosts: the cluster's Slurm control host and the node asked about. The model picks among the
# tools; it never names a host and never writes a command.

TELEPORT_IDENTITY = "readonly"  # a name under [modules.ssh.teleport.identities]
READ_TIMEOUT = "2m"
READ_ATTEMPTS = 2
NAME_CHARS = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_"

# How many catalog reads the agent may spend before it must answer. A deployment may override the
# number with {"extra_reads": N} under kv collection "teleport_read_flows", key "lookup_settings".
EXTRA_READS = 8

# The commands below are part of the program on purpose: a command never comes from a stored
# setting or from the model. A deployment that needs another one changes its copy of the program.
#
# The cluster manager's device record and power state, read on the Slurm control host; {node}
# becomes the node's name. Empty: the record is not read.
CLUSTER_MANAGER_COMMAND = 'cmsh -c "device use {node}; status; power status"'

# The site's own node health check in a mode that only reports, run on the node. Empty: the tool
# is not offered.
HEALTH_CHECK_COMMAND = ""

# The node's management controller (BMC), read on the node itself: the hardware event log and the
# chassis status. ipmitool needs root, and a login with access to the IPMI device could also power
# the node off, so the safe grant is one sudoers line for exactly the two read commands. A site
# that has it sets, for example, "sudo -n ipmitool sel elist last 30" and
# "sudo -n ipmitool chassis status". Empty: the tool is not offered.
BMC_EVENT_LOG_COMMAND = ""
BMC_CHASSIS_COMMAND = ""

# The outcome options: the agent must end with exactly one of them.
OUTCOMES = {
    "IN_SERVICE": "The node is in service (it runs jobs or is ready for them) and nothing read points at a problem on it.",
    "IN_SERVICE_DEGRADED": "The node is in service, but a read shows a problem on it: a failed health check, a GPU, a fabric port, a file system, a service or a hardware event.",
    "OUT_PLANNED": "The node is out of service on purpose: a person drained it for planned work, or a maintenance reservation holds it, and nothing read points at a fault. This holds however healthy the node looks. A drain whose reason names a failed check or an error is not planned work, whoever set it.",
    "OUT_FAULT": "The node is out of service and the reads show a fault on it that is still there. It does not matter who took the node out: a person, root or an automated check.",
    "OUT_RECOVERED": "A fault or an event nobody planned took the node out of service (it restarted, it stopped answering, a check failed), and the reads show that this is over and the node is healthy again. Never for a planned drain or a maintenance reservation. Returning it to service is a person's decision.",
    "UNREACHABLE": "The node is down or did not answer, so its own state could not be read.",
    "NOT_ALLOWED": "Teleport refused the read-only identity on this node, so its own state could not be read.",
    "UNCLEAR": "The reads do not settle why the node is in its state.",
}

# Whether the node is in service is a fact of its Slurm state, not a judgment: a state with one of
# these words is out of service. The agent is told, and an outcome that contradicts the fact is
# corrected below, with the agent's own choice kept in the result.
OUT_OF_SERVICE_WORDS = ["DRAIN", "DRAINING", "DRAINED", "DOWN", "FAIL", "FAILING", "MAINTENANCE", "MAINT", "NOT_RESPONDING", "POWERED_DOWN", "POWERING_DOWN", "POWER_DOWN", "INVALID_REG", "FUTURE", "UNKNOWN"]
CORRECTED = {
    "in service": {"OUT_FAULT": "IN_SERVICE_DEGRADED", "OUT_PLANNED": "UNCLEAR", "OUT_RECOVERED": "UNCLEAR"},
    "out of service": {"IN_SERVICE_DEGRADED": "OUT_FAULT", "IN_SERVICE": "UNCLEAR"},
}

def read_node_uptime():
    """Read the node's uptime and load (uptime). Use it to see whether the node answers at all, whether it restarted recently, and whether it is under load. An error here means the node could not be reached through Teleport. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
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

def read_slurmd_service():
    """Read whether the Slurm daemon on the node is running (systemctl is-active slurmd; exit code 0 means active). Use it when the node is DOWN or not responding in Slurm, or its Slurm state does not match its jobs. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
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

def read_failed_services():
    """Read which systemd services on the node are in a failed state (systemctl --failed). Use it when the node is out of service or misbehaves and nothing read so far says why, or to check that no service besides the Slurm daemon is broken. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "node"),
        "systemctl --failed --no-pager",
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

def read_kernel_log():
    """Read the node's recent kernel messages of warning level and above (journalctl -k -p warning). GPU errors (Xid), link changes of the fabric, memory and file system errors show here with their time. Use it to confirm or date a hardware fault the reason, an event or another read points at. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "node"),
        "journalctl -k -p warning -n 40 --no-pager",
        maximum_attempts = 2,
        activity_timeout = "2m",
        teleport_identity = param("teleport", "identity"),
        allowed_hosts = param("teleport", "bound"),
        maestro = {"use_result": True},
    )
    if r.is_err():
        return {"ok": False, "error": ("access denied by Teleport: this identity is not allowed on this host. " if "access denied by Teleport" in str(r.error) else "") + str(r.error)[-400:]}
    v = r.unwrap()
    return {"ok": True, "exit_code": v.exit_code, "output": (v.stdout + v.stderr)[-3000:], "teleport_session_id": v.teleport_session_id}

def read_slurmd_log():
    """Read the last lines of the Slurm daemon's log on the node (journalctl -u slurmd). Use it to see when the daemon started or stopped and why, for example after a restart of the node or when the daemon is not active. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "node"),
        "journalctl -u slurmd -n 30 --no-pager",
        maximum_attempts = 2,
        activity_timeout = "2m",
        teleport_identity = param("teleport", "identity"),
        allowed_hosts = param("teleport", "bound"),
        maestro = {"use_result": True},
    )
    if r.is_err():
        return {"ok": False, "error": ("access denied by Teleport: this identity is not allowed on this host. " if "access denied by Teleport" in str(r.error) else "") + str(r.error)[-400:]}
    v = r.unwrap()
    return {"ok": True, "exit_code": v.exit_code, "output": (v.stdout + v.stderr)[-3000:], "teleport_session_id": v.teleport_session_id}

def read_gpu_state():
    """Read the GPUs of the node with nvidia-smi. A few seconds. Use it when the reason, an event, a failed job or the health check mentions a GPU, or to confirm the GPUs of a node that should be healthy. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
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
    """Run the short DCGM diagnostic (dcgmi diag -r 1) on the node. It changes nothing, but takes up to a minute and loads the GPUs briefly: use it only on a node that runs no job, and only when the GPU state or the reason points at a GPU and nvidia-smi did not settle it. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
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

def read_partition_overview():
    """Read the state of all nodes of the cluster from the Slurm control host (sinfo -N -l). Use it to see whether the node is the only one in its state or part of a wider event. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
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

def read_recent_jobs():
    """Read the jobs that ran on the node in the last two days, ended ones included, from the Slurm control host (sacct; one job per line: id|user|state|exit code|end). Use it to see whether jobs failed on the node, and when, compared with the time the node went out of service. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "login"),
        "sacct -N " + param("target", "node") + " -X -n -P -S now-2days -o JobID,User,State,ExitCode,End",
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
    """Read the jobs on the node again from the Slurm control host (squeue; one job per line: id|user|state|time|name|nodes or reason). Use it only when the job list in the facts may have changed, for example on a draining node. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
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

def read_health_check():
    """Run the site's own node health check on the node, in the mode that only reports. One line per area (GPU, fabric, storage, services, hardware) with PASS or FAIL. Use it when the cluster manager's record says a health check failed, or when the node is out of service and nothing read so far says why. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "node"),
        param("checks", "health_check_command"),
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

def read_bmc_event_log():
    """Read the last entries of the hardware event log that the node's management controller (BMC) keeps (ipmitool sel elist): power supply, fan, temperature, memory and bus errors and restarts, each with its time. Use it when the cluster manager's record or the health check points at hardware, when the node restarted or went down and nothing read so far says why, or to date a hardware fault. An error such as 'a password is required' or 'must be superuser' means this login may not read the controller on this node: say that the hardware log could not be read. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "node"),
        param("checks", "bmc_event_log_command"),
        maximum_attempts = 2,
        activity_timeout = "2m",
        teleport_identity = param("teleport", "identity"),
        allowed_hosts = param("teleport", "bound"),
        maestro = {"use_result": True},
    )
    if r.is_err():
        return {"ok": False, "error": ("access denied by Teleport: this identity is not allowed on this host. " if "access denied by Teleport" in str(r.error) else "") + str(r.error)[-400:]}
    v = r.unwrap()
    return {"ok": True, "exit_code": v.exit_code, "output": (v.stdout + v.stderr)[-3000:], "teleport_session_id": v.teleport_session_id}

def read_bmc_chassis_status():
    """Read the chassis status from the node's management controller (ipmitool chassis status): power state, power, cooling and drive faults, and the last power event. Use it beside the hardware event log when a power or cooling problem is in question. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "node"),
        param("checks", "bmc_chassis_command"),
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

def read_lustre_state():
    """Read the Lustre file systems the node has mounted: usage per storage target, and targets that are inactive (lfs df -h). Use it when the reason, the health check, a kernel message or a failed job points at the shared file system. On a node without Lustre the command is not found: use read_filesystems there. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "node"),
        "lfs df -h",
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

def read_filesystems():
    """Read the node's file systems with their type and how full they are (df -hT), the shared ones included. Use it when the reason, the health check or a failed job points at storage: a missing mount or a full file system. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "node"),
        "df -hT -x tmpfs -x devtmpfs -x overlay",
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

def read_fabric_ports():
    """Read the state of the node's fabric ports (ibstat): active or down, link state, rate. Use it when the reason, the health check or a kernel message points at the network, or jobs on the node fail to start or to communicate. Read-only. Returns ok, exit_code, output, teleport_session_id; or ok False and error."""
    r = ssh.execute(
        param("target", "node"),
        "ibstat",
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

def _is_name(value):
    """A name the program will put into a command: letters, digits, dash, underscore, dot inside."""
    if type(value) != "string" or value == "" or len(value) > 64:
        return False
    for i in range(len(value)):
        if value[i] not in NAME_CHARS and not (value[i] == "." and 0 < i and i < len(value) - 1):
            return False
    return True

def _extra_reads():
    stored = kv.get("teleport_read_flows", "lookup_settings", maestro = {"use_result": True})
    if stored.is_ok() and stored.unwrap().found and type(stored.unwrap().value) == "dict":
        value = stored.unwrap().value.get("extra_reads")

        # A number read back from the store may come as a float.
        if type(value) in ("int", "float") and value >= 0 and value <= 20:
            return int(value)
    return EXTRA_READS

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

def _service(state):
    """Says whether Slurm has the node in service, from the words of its state."""
    if not state:
        return "unknown: the Slurm state could not be read"
    for entry in state:
        for word in entry.upper().replace("*", "").split("+"):
            if word in OUT_OF_SERVICE_WORDS:
                return "out of service"
    return "in service"

def _device_record(text, node):
    """Reads the cluster manager's two lines: '<node> ... [ UP ], <note>' and '<controller> ... [ ON ] <node>'."""
    record = {}
    for line in text.splitlines():
        line = line.strip()
        if "[" not in line or "]" not in line:
            continue
        value = line[line.index("[") + 1:line.index("]")].strip()
        rest = line[line.index("]") + 1:].strip(" ,")
        if line.startswith(node):
            record["status"] = value + ((", " + rest) if rest else "")
        elif rest == node:
            record["power"] = value
    return record

def _baseline(login, node, cluster, bound, reads):
    facts = {"state": [], "service": "", "reason": "", "set_by": "", "set_at": "", "jobs": [], "reservations": [], "events": [], "cluster_manager": "", "orchestrator_record": "", "could_not_read": []}

    r = _read(login, "scontrol show node %s --json" % node, bound, reads)
    parsed = json.decode(r["stdout"], None) if r["ok"] and r["exit_code"] == 0 else None
    nodes = parsed.get("nodes", []) if type(parsed) == "dict" else []
    if len(nodes) == 1:
        facts["state"] = _as_list(nodes[0].get("state"))
        facts["reason"] = str(nodes[0].get("reason", "") or "")
        facts["reservations"] = [{"name": name} for name in _as_list(nodes[0].get("reservation"))]
    else:
        facts["could_not_read"].append("Slurm state: " + (r["error"] or _short(r["stdout"] + r["stderr"]) or "no answer"))
    facts["service"] = _service(facts["state"])

    r = _read(login, "sacctmgr -n -P show event where nodes=%s format=NodeName,TimeStart,TimeEnd,State,Reason,User" % node, bound, reads)
    if r["ok"] and r["exit_code"] == 0:
        for row in _rows(r["stdout"])[:6]:
            if len(row) >= 6:
                facts["events"].append({"start": row[1], "end": row[2], "state": row[3], "reason": row[4], "user": row[5]})
        for event in facts["events"]:
            if event["end"] in ("Unknown", ""):
                facts["set_by"] = event["user"]
                facts["set_at"] = event["start"]
                if not facts["reason"]:
                    facts["reason"] = event["reason"]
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

    if CLUSTER_MANAGER_COMMAND:
        r = _read(login, CLUSTER_MANAGER_COMMAND.replace("{node}", node), bound, reads)
        record = _device_record(r["stdout"], node) if r["ok"] else {}
        if record:
            facts["cluster_manager"] = record
        else:
            facts["cluster_manager"] = "could not be read"
            facts["could_not_read"].append("cluster manager record: " + (r["error"] or _short(r["stdout"] + r["stderr"], 200) or "no answer"))
    else:
        facts["cluster_manager"] = "not configured for this cluster"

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

def _prompt(node, cluster, question, facts, extra_reads):
    return "\n".join([
        "You answer an operator's question about one compute node of a Slurm cluster. You can only read: no tool changes anything.",
        "",
        "Node: %s. Cluster: %s." % (node, cluster),
        ("The operator's question: " + question) if question else "The operator asked no question of their own. Give the standard answer: the node's state, why it is in it, who set it and when, its jobs and reservations, what the cluster manager says about it, and whether anything is wrong with it.",
        "",
        "Read a moment ago from Slurm, the cluster manager and the orchestrator's own records (JSON; could_not_read lists what failed):",
        json.encode(facts),
        "",
        "How to work:",
        "1. Start from the facts. If they answer the question, conclude at once, without a further read.",
        "2. If they leave open why the node is in its state, or whether something is wrong with it, read more: one tool at a time, each chosen from what the facts and the earlier reads show. Take the read that can confirm or rule out the most likely cause first. Do not repeat a read, and do not read what you already know.",
        "3. You may spend at most %d reads. Stop as soon as the evidence is enough." % extra_reads,
        "4. Whether the node is in service is not yours to judge: the fact 'service' says it, from the Slurm state (a drained, draining or down node and one in a maintenance reservation are out of service, whatever else is up). IN_SERVICE and IN_SERVICE_DEGRADED are only for a node that is in service; OUT_PLANNED, OUT_FAULT and OUT_RECOVERED only for one that is out of service.",
        "5. A sign of trouble on a node that is in service, such as a failed health check in the cluster manager's record or a job that failed on it, deserves a look before you call the node healthy.",
        "6. OUT_RECOVERED is only for a node that an unplanned fault or event took out of service, and only when that is over: for a restart, the node is up, its Slurm daemon runs, and the reads that match the recorded reason are clean. One read that looks fine is not enough. A node drained for planned work or held by a maintenance reservation is OUT_PLANNED however healthy it is: whether that work is done or still needed is not something the reads show, so do not judge it. A node drained because a check failed or an error occurred was not drained for planned work: it is OUT_FAULT while a read still shows the fault, and OUT_RECOVERED once the reads are clean.",
        "7. The GPU diagnostic loads the GPUs: never run it on a node that has a job.",
        "8. A read that fails with 'access denied by Teleport' means the read-only identity is not allowed on that host: choose NOT_ALLOWED and say so. One that fails with 'no tunnel connection', a refused connection or a timeout means the node did not answer: choose UNREACHABLE, and say what Slurm and the cluster manager report about it.",
        "",
        "Conclude with choose(CHOICE, DESCRIPTION). DESCRIPTION is the answer the operator reads: at most six short sentences in plain words,",
        "covering the state and the reason, who set it and when, jobs and reservations, what the further reads showed, and what could not be determined.",
        "Leave out what is empty or does not apply: for example, say nothing about who drained a node that is not drained.",
        "Use only the facts above and the tool outputs. Do not suggest commands, and do not say or imply that you changed anything.",
    ])

def node_lookup(node, question = ""):
    """Look up one node: what state it is in, why, who put it there, and what the evidence says.

    Args:
        node: string, The node's hostname, as the node registry knows it. Example: gpu-node-02
        question: string, Optional. What you want to know, in your own words; leave empty for the standard answer. Example: Why is it drained, and can it go back into service?

    Returns:
        dict: The outcome (verdict), a short answer, the facts read and the Teleport session of every read.
    """
    node = str(node).strip()
    question = str(question or "").strip()
    cluster = slurm.get_cluster_id()

    if not _is_name(node):
        return {
            "node": node,
            "cluster": cluster,
            "verdict": "REFUSED",
            "answer": "A node name may hold letters, digits, dashes, underscores and dots only, so nothing was read.",
            "reads": [],
        }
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
            "answer": "No Slurm control host of cluster %s could be reached, so nothing was read: %s" % (cluster, _short(found.error, 200) if found.is_err() else "none is registered"),
            "reads": [],
        }
    login = found.unwrap().hostname
    bound = [login, node]
    reads = []
    extra_reads = _extra_reads()
    facts = _baseline(login, node, cluster, bound, reads)

    # The catalog, in the order operators use these kinds of read. A tool whose command is empty is not offered.
    catalog = [
        (read_node_uptime, "read_node_uptime", True),
        (read_slurmd_service, "read_slurmd_service", True),
        (read_failed_services, "read_failed_services", True),
        (read_kernel_log, "read_kernel_log", True),
        (read_slurmd_log, "read_slurmd_log", True),
        (read_gpu_state, "read_gpu_state", True),
        (read_gpu_diagnostic, "read_gpu_diagnostic", True),
        (read_partition_overview, "read_partition_overview", True),
        (read_recent_jobs, "read_recent_jobs", True),
        (read_job_queue_again, "read_job_queue_again", True),
        (read_health_check, "read_health_check", HEALTH_CHECK_COMMAND != ""),
        (read_bmc_event_log, "read_bmc_event_log", BMC_EVENT_LOG_COMMAND != ""),
        (read_bmc_chassis_status, "read_bmc_chassis_status", BMC_CHASSIS_COMMAND != ""),
        (read_lustre_state, "read_lustre_state", True),
        (read_filesystems, "read_filesystems", True),
        (read_fabric_ports, "read_fabric_ports", True),
    ]
    tools = [entry[0] for entry in catalog if entry[2]]
    names = [entry[1] for entry in catalog if entry[2]]

    wrapped = agent.execute(
        _prompt(node, cluster, question, facts, extra_reads),
        OUTCOMES,
        tools,
        {
            "target": {"node": node, "login": login},
            "teleport": {"identity": TELEPORT_IDENTITY, "bound": bound},
            "checks": {
                "health_check_command": HEALTH_CHECK_COMMAND or "true",
                "bmc_event_log_command": BMC_EVENT_LOG_COMMAND or "true",
                "bmc_chassis_command": BMC_CHASSIS_COMMAND or "true",
            },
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
        corrected = CORRECTED.get(facts["service"], {}).get(verdict)
        if corrected:
            agent_summary["chose"] = verdict
            agent_summary["corrected_because"] = "Slurm has the node %s (%s), which the outcome %s contradicts." % (facts["service"], "+".join(facts["state"]), verdict)
            verdict = corrected

    return {
        "node": node,
        "cluster": cluster,
        "verdict": verdict,
        "answer": answer,
        "facts": facts,
        "reads": reads,
        "agent": agent_summary,
        "tools_offered": names,
        "teleport_identity": TELEPORT_IDENTITY,
        "bound_hosts": bound,
    }

register_workflow(node_lookup)
