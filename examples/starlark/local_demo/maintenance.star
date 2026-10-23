# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

def run_maintenance_demo(instance, zone, reason):
    """Simulate a durable maintenance workflow for a GCP VM.

    Args:
        instance: string, Compute Engine VM name.
        zone: string, GCP zone containing the VM.
        reason: string, Reason for the maintenance request.

    Returns:
        dict, Completed simulation details.
    """
    if not instance:
        fail("instance is required")
    if not zone:
        fail("zone is required")
    if not reason:
        fail("reason is required")

    print("Accepted maintenance request for " + instance + " in " + zone)
    sleep("1s")
    print("Validated simulated GCP preconditions")
    sleep("1s")
    print("Completed simulated maintenance for " + instance)

    return {
        "instance": instance,
        "zone": zone,
        "reason": reason,
        "status": "completed",
        "mode": "simulation",
    }

register_workflow(run_maintenance_demo)
