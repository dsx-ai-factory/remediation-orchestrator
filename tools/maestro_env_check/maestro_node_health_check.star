# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Remediation Orchestrator node health check -- copy this block and paste it into the REPL at
#   /debug/repl on your deployment.
# Set HOSTNAME. This example uses the public runbooks module. The operator must
# configure its healthcheck_script_path and install the supported health-check tool first.

HOSTNAME = "<hostname>"
ALLOW_ALLOCATED = False

def node_id_for_hostname(hostname):
    node = noderegistry.get_node_by_hostname(hostname)
    if not node:
        fail("noderegistry has no node for {}".format(hostname))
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

def run_node_health_check(hostname):
    assert_safe_to_check(hostname)
    node_id = node_id_for_hostname(hostname)
    config = runbooks.cluster_config("")
    res = runbooks.health_check(config, node_id, maestro = {"use_result": True})
    if res.is_err():
        print("healthcheck failed to run:", res.error)
        return False

    hc = res.unwrap()
    print("result:", hc.result)
    print("message:", hc.message)
    return hc.result == "PASS"

run_node_health_check(HOSTNAME)
