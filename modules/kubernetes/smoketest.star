# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# Kubernetes connectivity smoke test.
#
# This intentionally exercises only the connection path and the baseline read
# access needed to inspect the cluster. It is not an exhaustive permission
# inventory.

def smoke():
    """Verify Kubernetes server discovery and bounded node and pod lists."""
    result = kubernetes.check_connectivity()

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
