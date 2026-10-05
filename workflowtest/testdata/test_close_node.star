# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

def test_close_node(node, message, update_message):
    """Close one BCM node and return the production module result.

    Args:
      node: string, the node name
      message: string, the status message
      update_message: bool, whether BCM updates the status message
    Returns:
      bool, whether BCM closed the node
    """
    return bcm_primary.close_node(
        node,
        message = message,
        update_message = update_message,
    )

def test_fail():
    """Fail so the harness can verify terminal error reporting."""
    fail("expected workflow failure")

register_workflow(test_close_node)
register_workflow(test_fail)
