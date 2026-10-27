# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Remediation Orchestrator single node validation -- copy this block and paste it into the REPL at
#   /debug/repl on your deployment.
# Set HOSTNAME and FEATURES. This example uses the public runbooks module.
# Each selected feature requires operator configuration and its runtime tools.

HOSTNAME = "<hostname>"
ALLOW_ALLOCATED = False
FAIL_FAST = True
PERFORM_SNST = True

# Replace with configured test names or supported built-in features.
FEATURES = ["healthcheck"]

def node_id_for_hostname(hostname):
    node = noderegistry.get_node_by_hostname(hostname)
    if not node:
        fail("noderegistry has no node for {}".format(hostname))
    if not node.datacenter_node_id:
        fail("noderegistry node {} has no datacenter_node_id".format(hostname))
    return node.datacenter_node_id

def assert_safe_to_validate(hostname):
    node = slurm.get_node_by_key(hostname, wait_for_sync = True)
    print("slurm_state:", node.scontrol_state)
    print("reservations:", node.active_reservations)
    print("reason:", node.reason)
    if not ALLOW_ALLOCATED and "ALLOCATED" in node.scontrol_state:
        fail("node is ALLOCATED; set ALLOW_ALLOCATED = True to override")

def run_single_node_validation(hostname):
    if len(FEATURES) == 0:
        fail("FEATURES must include at least one configured validation feature")

    assert_safe_to_validate(hostname)
    node_id = node_id_for_hostname(hostname)
    config = runbooks.cluster_config("", feature_flags = FEATURES)
    res = runbooks.single_node_validation(
        config,
        node_id,
        fail_fast = FAIL_FAST,
        perform_snst = PERFORM_SNST,
        maestro = {"use_result": True},
    )
    if res.is_err():
        print("single_node_validation failed to run:", res.error)
        return False

    snv = res.unwrap()
    print("success:", snv.success)
    print("test_id:", snv.test_id)
    print("test_outputs:", snv.test_outputs)
    return snv.success

run_single_node_validation(HOSTNAME)
