# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Kubernetes connectivity smoke test.
#
# This intentionally exercises only the connection path and the baseline read
# access needed to inspect the cluster. It is not an exhaustive permission
# inventory.
#
# Connection, kubeconfig, and RBAC failures are returned as passed=False rather
# than raised, so the runner reports them as a failed check against the config
# or cluster instead of a Remediation Orchestrator error.

def smoke():
    """Verify Kubernetes server discovery and bounded node and pod lists.

    Returns:
        dict: connectivity check result.
    """
    check = kubernetes.check_connectivity(maestro = {"use_result": True})
    if check.is_err():
        print("Kubernetes connectivity check failed: {}".format(check.error))
        return {"passed": False, "error": check.error}

    result = check.unwrap()
    print("Kubernetes context: {}".format(result["cluster_name"]))
    print("Kubernetes server version: {}".format(result["server_version"]))
    print("Nodes returned: {}".format(result["node_count"]))
    print("Pods returned: {}".format(result["pod_count"]))

    return {
        "passed": True,
        "cluster_name": result["cluster_name"],
        "server_version": result["server_version"],
        "node_count": result["node_count"],
        "pod_count": result["pod_count"],
    }

register_workflow(smoke)
