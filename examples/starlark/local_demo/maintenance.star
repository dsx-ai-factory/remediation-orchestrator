# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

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
