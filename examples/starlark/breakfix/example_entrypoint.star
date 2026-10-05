# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""HTTP entrypoint for the local Slurm remediation example."""

REQUESTS_COLLECTION = "example_remediation_requests"

def request_remediation(hostname, summary):
    """Drain a MiniSlurm node and submit it for remediation.

    Submitting the same node again resets its request state so the example can
    be run repeatedly.

    Args:
        hostname: string, MiniSlurm worker hostname to remediate.
        summary: string, short description of the observed problem.

    Returns:
        dict: the request recorded in the durable key-value store.
    """
    if not hostname:
        fail("hostname must not be empty")
    if not summary:
        fail("summary must not be empty")

    slurm.drain_node(
        hostname,
        "Maestro example remediation: " + summary,
        wait_for_sync = True,
    )

    request = {
        "hostname": hostname,
        "summary": summary,
        "status": "pending",
    }
    kv.set(REQUESTS_COLLECTION, hostname, request)
    print("submitted remediation request for node " + hostname)
    return request

register_workflow(request_remediation)
