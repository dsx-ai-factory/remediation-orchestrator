# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Local node inventory used by the MiniSlurm example."""

def populate_example_inventory():
    """Register the MiniSlurm controller used to execute scontrol commands."""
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
