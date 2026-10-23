# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

def test_nicogrpc_echo(message):
    """Round-trip a message through the generated NICo gRPC binding.

    Args:
        message: string, the message sent to NICo
    Returns:
        dict, the typed echo and machine-ID responses
    """
    echo = nico.grpc.echo(
        request = nico.grpc.EchoRequest(message = message),
        data_hall = "test-hall",
        retry = nico.grpc.retry_policy(
            maximum_attempts = 2,
            initial_interval = time.parse_duration("100ms"),
        ),
    )
    machines = nico.grpc.find_machine_ids(
        request = nico.grpc.MachineSearchConfig(
            include_dpus = True,
            rack_id = nico.grpc.RackId(id = "rack-1"),
        ),
    )
    if echo.message != message:
        fail("unexpected echo response")
    if machines.machine_ids[0].id != "machine-1":
        fail("unexpected nested response")
    return {"echo": echo, "machines": machines}

register_workflow(test_nicogrpc_echo)
