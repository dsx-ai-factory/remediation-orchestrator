# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Local node inventory used by the MiniSlurm example."""

# CI-test: Keep this example inventory easy to inspect during CI review.
def populate_example_inventory():
    """Register the MiniSlurm controller used to execute scontrol commands.

    Returns:
        list: workflow result.
    """
    return [{
        "datacenter_node_id": "minislurm-controller",
        "cluster_id": "example",
        "hostname": "localhost",
        "identifiers": {},
        "tags": ["scontrol-host"],
    }]

inventory_workflow = register_workflow(populate_example_inventory)
scriptnoderegistrypopulator.set_noderegistry_populator(
    "populate_example_inventory",
    inventory_workflow,
    data_source = "Slurm",
)
