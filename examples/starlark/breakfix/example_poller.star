# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Scheduled poller for the local Slurm remediation example."""

REQUESTS_COLLECTION = "example_remediation_requests"
REMEDIATION_SCRIPT = "example_remediation.star"
REMEDIATION_WORKFLOW = "remediate_node"

def _is_safely_drained(node):
    has_drained_state = False
    for state in node.scontrol_state:
        if state in ["DRAIN", "DOWN"]:
            has_drained_state = True
        if state in ["ALLOCATED", "COMPLETING", "PLANNED"]:
            return False
    return has_drained_state

def poll_remediation_requests():
    """Find pending requests and run their remediation workflows.

    Returns:
        dict: counts and results for requests processed by this poll.
    """
    page = kv.list(REQUESTS_COLLECTION, limit = 100)
    results = []

    for item in page.items:
        request = item["value"]
        if request.get("status") != "pending":
            continue

        hostname = item["key"]
        node = slurm.get_node_by_key(hostname, wait_for_sync = False)
        if not _is_safely_drained(node):
            updated = dict(request)
            updated["status"] = "needs_attention"
            updated["error"] = "node is not safely drained in Slurm"
            kv.set(REQUESTS_COLLECTION, hostname, updated)
            results.append({
                "hostname": hostname,
                "status": updated["status"],
            })
            continue

        updated = dict(request)
        updated["status"] = "remediating"
        kv.set(REQUESTS_COLLECTION, hostname, updated)

        print("starting remediation for node " + hostname)
        handle = childworkflow.run_workflow(
            REMEDIATION_SCRIPT,
            REMEDIATION_WORKFLOW,
            {"hostname": hostname},
        )
        result = handle.get()

        if result.status == "passed":
            results.append({
                "hostname": hostname,
                "status": result.data["status"],
                "workflow_id": result.workflow_id,
            })
        else:
            failed = dict(updated)
            failed["status"] = "failed"
            failed["error"] = result.err
            kv.set(REQUESTS_COLLECTION, hostname, failed)
            results.append({
                "hostname": hostname,
                "status": "failed",
                "workflow_id": result.workflow_id,
            })

    return {
        "processed_count": len(results),
        "results": results,
    }

poller_workflow = register_workflow(poll_remediation_requests, max_concurrency = 1)
temporal.schedule(
    "example-remediation-poller",
    poller_workflow,
    ["* * * * *"],
)
