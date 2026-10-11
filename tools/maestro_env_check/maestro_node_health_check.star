# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# Remediation Orchestrator node health check -- copy this block and paste it into the REPL at
#   /debug/repl on your deployment.
# Set HOSTNAME, then submit. The cluster_id is taken from the REPL session
# (set via the "Cluster ID" field on Create REPL Session) or the deployment
# default; no need to hardcode it here.

HOSTNAME = "<hostname>"
ALLOW_ALLOCATED = False

def node_id_for_hostname(cluster_id, hostname):
    node = noderegistry.get_node_by_hostname(cluster_id, hostname)
    if not node:
        fail("noderegistry has no node for {} in {}".format(hostname, cluster_id))
    if not node.datacenter_node_id:
        fail("noderegistry node {} has no datacenter_node_id".format(hostname))
    return node.datacenter_node_id

def assert_safe_to_check(hostname):
    node = slurm.get_node_by_key(hostname, wait_for_sync = True)
    print("slurm_state:", node.scontrol_state)
    print("reservations:", node.active_reservations)
    print("reason:", node.reason)
    if not ALLOW_ALLOCATED and "ALLOCATED" in node.scontrol_state:
        fail("node is ALLOCATED; set ALLOW_ALLOCATED = True to override")

def run_node_health_check(cluster_id, hostname):
    assert_safe_to_check(hostname)
    node_id = node_id_for_hostname(cluster_id, hostname)
    cfg = runbooks.cluster_config(
        cluster_id,
        healthcheck_script_path = "/cm/shared/healthcheck/healthcheck.py",
    )

    res = runbooks.health_check(cfg, node_id, direct_ssh = True, maestro = {"use_result": True})
    if res.is_err():
        print("healthcheck failed to run:", res.error)
        return False

    hc = res.unwrap()
    print("result:", hc.result)
    print("message:", hc.message)
    if hc.test_output:
        print("checks:", hc.test_output.checks_count, "failed:", hc.test_output.fail_count)
        print("failed_detail:", hc.test_output.failed_detail)
    return hc.result == "PASS"

run_node_health_check(slurm.get_cluster_id(), HOSTNAME)
