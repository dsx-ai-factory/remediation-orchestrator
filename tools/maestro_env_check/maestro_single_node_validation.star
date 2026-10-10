# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# Remediation Orchestrator single node validation -- copy this block and paste it into the REPL at
#   /debug/repl on your deployment.
# Set HOSTNAME. The cluster_id is taken from the REPL session (set via the
# "Cluster ID" field on Create REPL Session) or the deployment default.
# For real validation, fill CONFIG from the env's breakfix cluster_config;
# do not load the whole breakfix script into the REPL.

HOSTNAME = "<hostname>"
ALLOW_ALLOCATED = False
FAIL_FAST = True
PERFORM_SNST = True

# Replace this with the environment's real runbooks.cluster_config(...) from
# workflow_scripts/<env>/breakfix.star. single_node_validation runs the tests
# listed in CONFIG.feature_flags; an empty feature_flags list only proves the
# node is reachable.
CONFIG = runbooks.cluster_config(slurm.get_cluster_id())

def node_id_for_hostname(cluster_id, hostname):
    node = noderegistry.get_node_by_hostname(cluster_id, hostname)
    if not node:
        fail("noderegistry has no node for {} in {}".format(hostname, cluster_id))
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

def run_single_node_validation(cluster_id, hostname):
    if len(CONFIG.feature_flags) == 0:
        fail("CONFIG.feature_flags is empty; paste the env's real cluster_config before running SNV")

    assert_safe_to_validate(hostname)
    node_id = node_id_for_hostname(cluster_id, hostname)
    res = runbooks.single_node_validation(
        CONFIG,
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

run_single_node_validation(slurm.get_cluster_id(), HOSTNAME)
