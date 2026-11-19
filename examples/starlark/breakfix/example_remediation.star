# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Agent-assisted Slurm and BCM remediation flow for the local example."""

REQUESTS_COLLECTION = "example_remediation_requests"

RemediationStates = struct(
    START = "start",
    PREPARE = "prepare",
    AGENT_TRIAGE = "agent_triage",
    VALIDATE = "validate",
    COMPLETE = "complete",
    ESCALATE = "escalate",
)

def _is_safely_drained(node):
    has_drained_state = False
    for state in node.scontrol_state:
        if state in ["DRAIN", "DOWN"]:
            has_drained_state = True
        if state in ["ALLOCATED", "COMPLETING", "PLANNED"]:
            return False
    return has_drained_state

def agent_inspect_node():
    """Inspect the request together with live Slurm and BCM state."""
    collection = param("request", "collection")
    hostname = param("request", "hostname")
    stored = kv.get(collection, hostname)
    if not stored.found:
        return {
            "success": False,
            "message": "remediation request not found",
        }

    node = slurm.get_node_by_key(hostname, wait_for_sync = False)
    bcm_status = bcm_example.get_node_status(hostname)
    return {
        "success": True,
        "hostname": hostname,
        "summary": stored.value["summary"],
        "request_status": stored.value["status"],
        "slurm_states": node.scontrol_state,
        "bcm_status": bcm_status.status,
    }

def agent_power_on_node():
    """Ensure a safely drained node is powered on through BCM."""
    collection = param("request", "collection")
    hostname = param("request", "hostname")
    stored = kv.get(collection, hostname)
    if not stored.found:
        return {
            "success": False,
            "message": "remediation request not found",
        }

    request = stored.value
    if request.get("status") != "remediating":
        return {
            "success": False,
            "message": "node is not ready for remediation",
        }

    node = slurm.get_node_by_key(hostname, wait_for_sync = False)
    has_drained_state = False
    has_active_work = False
    for state in node.scontrol_state:
        if state in ["DRAIN", "DOWN"]:
            has_drained_state = True
        if state in ["ALLOCATED", "COMPLETING", "PLANNED"]:
            has_active_work = True
    if not has_drained_state or has_active_work:
        return {
            "success": False,
            "message": "refusing BCM action because the node is not safely drained",
        }

    if not bcm_example.power_on_node(hostname):
        return {
            "success": False,
            "message": "BCM did not power on the node",
        }

    updated = dict(request)
    updated["remediation_applied"] = True
    updated["last_action"] = "ensured node power is on through BCM"
    kv.set(collection, hostname, updated)
    return {
        "success": True,
        "action": updated["last_action"],
    }

def _get_request(hostname):
    stored = kv.get(REQUESTS_COLLECTION, hostname)
    if not stored.found:
        fail("remediation request not found for node " + hostname)
    return stored.value

def _prepare_node(hostname):
    request = _get_request(hostname)
    if request.get("status") == "resolved":
        return request
    if request.get("status") not in ["pending", "remediating", "failed", "needs_attention"]:
        fail("remediation request has unsupported status for node " + hostname)

    node = slurm.get_node_by_key(hostname, wait_for_sync = False)
    if not _is_safely_drained(node):
        return RemediationStates.ESCALATE

    updated = dict(request)
    updated["status"] = "remediating"
    updated["attempt"] = request.get("attempt", 0) + 1
    updated["remediation_applied"] = False
    kv.set(REQUESTS_COLLECTION, hostname, updated)
    print("prepared remediation for node " + hostname)
    return RemediationStates.AGENT_TRIAGE

def _run_agent_triage(hostname):
    prompt = (
        "Investigate MiniSlurm node %s. " % hostname +
        "First inspect its request, Slurm state, and BCM power state. The node " +
        "must be drained and free of active work before any BCM action. If it " +
        "is safe, use the power-on tool once. Choose RETURN_TO_SERVICE only " +
        "after that tool succeeds; otherwise choose ESCALATE."
    )
    choices = {
        "RETURN_TO_SERVICE": "The BCM action succeeded; validate and resume the node.",
        "ESCALATE": "Automated remediation is unsafe or could not be completed.",
    }
    tool_params = {
        "request": {
            "collection": REQUESTS_COLLECTION,
            "hostname": hostname,
        },
    }
    wrapped = agent.execute(
        prompt,
        choices,
        [agent_inspect_node, agent_power_on_node],
        tool_params,
        label = "example-remediation",
        debug_metadata = {"hostname": hostname},
        maestro = {"use_result": True},
    )

    if wrapped.is_err():
        choice = "ERROR"
        description = "agent execution failed: %s" % wrapped.error()
    else:
        result = wrapped.unwrap()
        choice = result.choice
        description = result.description

    request = _get_request(hostname)
    updated = dict(request)
    updated["agent_choice"] = choice
    updated["agent_description"] = description
    kv.set(REQUESTS_COLLECTION, hostname, updated)
    print("agent selected %s for node %s" % (choice, hostname))

    if choice == "RETURN_TO_SERVICE":
        return RemediationStates.VALIDATE
    return RemediationStates.ESCALATE

def _validate_node(hostname):
    request = _get_request(hostname)
    if not request.get("remediation_applied", False):
        return RemediationStates.ESCALATE

    node = slurm.get_node_by_key(hostname, wait_for_sync = False)
    bcm_status = bcm_example.get_node_status(hostname)
    if not _is_safely_drained(node) or bcm_status.status != "UP":
        return RemediationStates.ESCALATE

    updated = dict(request)
    updated["validated_slurm_states"] = node.scontrol_state
    updated["validated_bcm_status"] = bcm_status.status
    kv.set(REQUESTS_COLLECTION, hostname, updated)
    print("validated Slurm and BCM state for node " + hostname)
    return RemediationStates.COMPLETE

def _complete_remediation(hostname):
    slurm.set_slurm_state(hostname, "RESUME", wait_for_sync = True)

    request = _get_request(hostname)
    updated = dict(request)
    updated["status"] = "resolved"
    updated["validated"] = True
    kv.set(REQUESTS_COLLECTION, hostname, updated)
    print("returned node to service: " + hostname)
    return updated

def _escalate_remediation(hostname):
    request = _get_request(hostname)
    updated = dict(request)
    updated["status"] = "needs_attention"
    kv.set(REQUESTS_COLLECTION, hostname, updated)
    print("left node drained for manual attention: " + hostname)
    return updated

def remediate_node(hostname):
    """Run an agent-assisted remediation state machine for a drained node.

    Args:
        hostname: string, MiniSlurm worker hostname to remediate.

    Returns:
        dict: the final remediation request stored by the workflow.
    """
    if not hostname:
        fail("hostname must not be empty")

    def prepare(_):
        return _prepare_node(hostname)

    def agent_triage(_):
        return _run_agent_triage(hostname)

    def validate(_):
        return _validate_node(hostname)

    def complete(_):
        return _complete_remediation(hostname)

    def escalate(_):
        return _escalate_remediation(hostname)

    return patterns.sequence("example remediation", {
        RemediationStates.START: RemediationStates.PREPARE,
        RemediationStates.PREPARE: prepare,
        RemediationStates.AGENT_TRIAGE: agent_triage,
        RemediationStates.VALIDATE: validate,
        RemediationStates.COMPLETE: complete,
        RemediationStates.ESCALATE: escalate,
    }, start = RemediationStates.START, strict = False)

def remediation_failure_handler(hostname, error = None, errors = None):
    """Record a failed remediation while leaving its node drained.

    Args:
        hostname: string, MiniSlurm worker hostname being remediated.
        error: string, most recent workflow error supplied by Remediation Orchestrator.
        errors: list[string], workflow error history supplied by Remediation Orchestrator.
    """
    stored = kv.get(REQUESTS_COLLECTION, hostname)
    if not stored.found:
        return

    message = str(error) if error != None else "remediation workflow failed"
    if errors:
        message = str(errors[-1])

    updated = dict(stored.value)
    updated["status"] = "failed"
    updated["error"] = message
    kv.set(REQUESTS_COLLECTION, hostname, updated)

def remediation_cancel_handler(hostname):
    """Record cancellation while preserving completed requests.

    Args:
        hostname: string, MiniSlurm worker hostname being remediated.
    """
    stored = kv.get(REQUESTS_COLLECTION, hostname)
    if not stored.found or stored.value.get("status") == "resolved":
        return

    updated = dict(stored.value)
    updated["status"] = "failed"
    updated["error"] = "remediation workflow canceled"
    kv.set(REQUESTS_COLLECTION, hostname, updated)

register_workflow(
    remediate_node,
    on_cancel = remediation_cancel_handler,
    on_failure = remediation_failure_handler,
    circuit_breaker = {
        "threshold": 5,
        "interval": "1m",
        "auto_reset": True,
    },
)
