# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# SSH connectivity smoke test.
#
# Verifies the minimum reachability needed before running Remediation Orchestrator workflows
# against a node. Using the host supplied in the ssh module's onboarding form
# (smoke_test_host), it checks that Remediation Orchestrator can:
# - run ssh.bash directly against the host; and
# - run command.execute (command transport) against the host.
#
# This is a reachability check only. It does not verify role permissions,
# sudoers policy, Slurm authorization, or whether the connected user has the
# authority needed for specific workflow actions.

SSH_GUIDANCE = "Check Maestro SSH credentials and Teleport configuration, and confirm the host is reachable from Maestro. If using Teleport with configured labels, ensure the effective Teleport lookup hostname exactly matches the Teleport node's hostname label or real hostname field. For jumpbox connections, this is teleport.jumpbox when set, otherwise the SSH jumpbox value before the first dot; for direct connections, it is the target host."
COMMAND_GUIDANCE = "Check command transport configuration and that the host is reachable via the configured execution method."

def ok(res):
    return res.exit_code == 0

def guidance_for_error(error, guidance):
    if "parent directory not writable" in error or "ExecutionManagementDirectory" in error:
        return guidance + " The SSH module could not write its remote execution management directory. Remove or chown the stale directory shown in the error on the target host, or update the ssh execution_management_directory config to a path writable by the current service account."
    return guidance

def print_result(label, res):
    print("--- {} ---".format(label))
    print("exit: {}".format(res.exit_code))
    if res.stdout:
        print("stdout: {}".format(res.stdout.strip()[:240]))
    if res.stderr:
        print("stderr: {}".format(res.stderr.strip()[:240]))

def print_error(label, error, guidance):
    print("--- {} ---".format(label))
    print("error: {}".format(error[:240]))
    print("guidance: {}".format(guidance))

def run_check(label, result, guidance):
    if result.is_err():
        print_error(label, result.error, guidance_for_error(result.error, guidance))
        return False

    res = result.unwrap()
    print_result(label, res)
    passed = ok(res)
    if not passed:
        print("guidance: {}".format(guidance))
    return passed

def smoke(hostname):
    """Verify SSH and command-transport reachability to a host.

    Args:
        hostname: string, the host to run ssh.bash and command.execute against.
    """
    print("target host: {}".format(hostname))
    print("")

    ssh_ok = run_check(
        "maestro -> host ssh.bash",
        ssh.bash(hostname, "hostname; whoami", maestro = {"use_result": True}),
        SSH_GUIDANCE,
    )

    command_ok = run_check(
        "maestro -> host command.execute",
        command.execute("", "hostname; whoami", hostname = hostname, maestro = {"use_result": True}),
        COMMAND_GUIDANCE,
    )

    passed = ssh_ok and command_ok
    print("")
    if passed:
        print("OK ssh.bash and command.execute reachability to {} verified".format(hostname))
    else:
        print("FAIL ssh.bash or command.execute reachability to {} failed".format(hostname))

    return {"passed": passed}

register_workflow(smoke)
