# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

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
