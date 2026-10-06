# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# Remediation Orchestrator SSH direct reachability check.
#
# This REPL snippet verifies the minimum reachability needed before running
# workflows that use ssh.bash or command transport against Slurm nodes.
# It confirms:
# - a current management node and compute node can be discovered;
# - the orchestrator can run ssh.bash against the management node;
# - the orchestrator can run ssh.bash against the compute node; and
# - the orchestrator can run command.execute on the compute node.
#
# The snippet also runs advisory diagnostics for management-to-compute DNS and
# management-to-compute ping. Those advisory checks help explain cluster
# wiring, but they do not decide the final pass/fail result. Some clusters are
# configured for the orchestrator to SSH directly to compute nodes, so management-node
# DNS or ICMP reachability to compute nodes may not be required for normal
# operation.
#
# When required checks pass, operators can expect simple ssh.bash workflow steps
# to work against both the selected management node and the selected compute
# node, and command.execute workflow steps to work against the selected compute
# node. Advisory failures should still be investigated if the relevant workflow
# path depends on that capability.
#
# This is only a reachability check. It does not verify role permissions,
# sudoers policy, Slurm authorization, file access, service account privileges,
# or whether the connected user can perform the specific operational actions a
# workflow may later request. Passing this snippet means the orchestrator can reach the
# selected nodes and run simple commands through the expected transports; it
# does not prove those commands have the authority needed for every workflow.
#
# Prerequisites:
# - Run from a Remediation Orchestrator Starlark REPL with noderegistry, ssh, and command
#   builtins available.
# - At least one current management node exists, preferably tagged scontrol-host
#   or named with mgmt or management.
# - At least one current compute node exists without the scontrol-host tag.
# - The orchestrator has SSH access to the management node and compute node.
# - The orchestrator's command transport is configured for the compute node.
# - Optional advisory checks require management-node DNS/ping reachability to
#   the compute hostname.

def ok(res):
    return res.exit_code == 0

def status(passed):
    if passed:
        return "pass"
    return "fail"

def print_guidance(guidance):
    print("guidance: {}".format(guidance))

def guidance_for_error(error, guidance):
    if "parent directory not writable" in error or "ExecutionManagementDirectory" in error:
        return guidance + " The SSH module could not write its remote execution management directory. Remove or chown the stale directory shown in the error on the target host, or update the ssh execution_management_directory config to a path writable by the current service account."
    return guidance

def add_result(results, label, passed, required, guidance):
    results.append([label, passed, required, guidance])

def print_activity_error(label, error, guidance):
    print("--- {} ---".format(label))
    print("error: {}".format(error[:240]))
    print_guidance(guidance)

def print_result(label, res, guidance):
    print("--- {} ---".format(label))
    print("exit: {}".format(res.exit_code))
    if res.stdout:
        print("stdout: {}".format(res.stdout.strip()[:240]))
    if res.stderr:
        print("stderr: {}".format(res.stderr.strip()[:240]))
    if res.exit_code != 0:
        print_guidance(guidance)

def run_ssh_bash(label, hostname, cmd, guidance):
    result = ssh.bash(hostname, cmd, maestro = {"use_result": True})
    if result.is_err():
        resolved_guidance = guidance_for_error(result.error, guidance)
        print_activity_error(label, result.error, resolved_guidance)
        return [False, resolved_guidance]

    res = result.unwrap()
    print_result(label, res, guidance)
    return [ok(res), guidance]

def run_command_execute(label, node_id, cmd, guidance):
    result = command.execute(node_id, cmd, maestro = {"use_result": True})
    if result.is_err():
        resolved_guidance = guidance_for_error(result.error, guidance)
        print_activity_error(label, result.error, resolved_guidance)
        return [False, resolved_guidance]

    res = result.unwrap()
    print_result(label, res, guidance)
    return [ok(res), guidance]

def requirement_label(required):
    if required:
        return "required"
    return "advisory"

def print_summary(results):
    print("")
    print("SSH wiring summary")
    for r in results:
        print("{} [{}]: {}".format(r[0], requirement_label(r[2]), status(r[1])))
        if r[1] != True:
            print("  guidance: {}".format(r[3]))

def sh_quote(s):
    return "'" + s.replace("'", "'\"'\"'") + "'"

def find_mgmt_node():
    # Prefer nodes explicitly tagged as the Slurm/control host.
    for n in noderegistry.list_nodes(exact_tags = ["scontrol-host"], sync_status = "current"):
        return n

    # Fallback across common management-node hostname conventions.
    for hostname_fragment in ["mgmt", "management"]:
        for n in noderegistry.list_nodes(hostname = hostname_fragment, sync_status = "current"):
            return n

    return None

def same_node(a, b):
    if a == None or b == None:
        return False
    return a.hostname == b.hostname or a.datacenter_node_id == b.datacenter_node_id

def find_compute_node(mgmt):
    for n in noderegistry.list_nodes(sync_status = "current"):
        if same_node(n, mgmt):
            continue
        if "scontrol-host" not in (n.tags or []):
            return n
    return None

MISSING_MGMT_GUIDANCE = "Check noderegistry sync, the scontrol-host tag, and mgmt/management hostname conventions."
MISSING_COMPUTE_GUIDANCE = "Check noderegistry sync and node tags; compute nodes should not be tagged scontrol-host."
MGMT_SSH_GUIDANCE = "Check Maestro SSH credentials and Teleport configuration. If using Teleport with configured labels, ensure the effective Teleport lookup hostname exactly matches the Teleport node's hostname label or real hostname field. For jumpbox connections, this is teleport.jumpbox when set, otherwise the SSH jumpbox value before the first dot; for direct connections, it is node.hostname."
COMPUTE_SSH_GUIDANCE = "Check direct compute SSH configuration and hostname resolution from Maestro. If SSH fails here but not to the management node, this is likely a resolution or configuration error. Make sure the node hostname is correct."
MGMT_DNS_GUIDANCE = "This may be acceptable for direct-SSH clusters. If workflows require management-to-compute hostname resolution, investigate DNS and possible hardware-provider-side networking issues."
MGMT_PING_GUIDANCE = "This may be acceptable for direct-SSH clusters or ICMP-restricted environments. Investigate provider routing and node reachability only if workflows require management-to-compute network access."
COMMAND_EXECUTE_GUIDANCE = "Check command transport configuration and datacenter_node_id mapping."

def check_dns_from_mgmt(mgmt, compute):
    host = sh_quote(compute.hostname)
    return run_ssh_bash("mgmt -> compute DNS", mgmt.hostname, "getent hosts {} || nslookup {}".format(host, host), MGMT_DNS_GUIDANCE)

def check_ping_from_mgmt(mgmt, compute):
    return run_ssh_bash("mgmt -> compute ping", mgmt.hostname, "ping -c 1 {}".format(sh_quote(compute.hostname)), MGMT_PING_GUIDANCE)

def ssh_wiring_check():
    mgmt = find_mgmt_node()
    compute = find_compute_node(mgmt)

    if mgmt == None:
        print("FAIL no current mgmt node found")
        print_guidance(MISSING_MGMT_GUIDANCE)
        return False
    if compute == None:
        print("FAIL no current compute node found")
        print_guidance(MISSING_COMPUTE_GUIDANCE)
        return False

    print("mgmt:    {} ({})".format(mgmt.hostname, mgmt.datacenter_node_id))
    print("compute: {} ({})".format(compute.hostname, compute.datacenter_node_id))
    print("")

    results = []

    # Test 1: verifies that the orchestrator can SSH directly to the mgmt node.
    mgmt_res = run_ssh_bash("maestro -> mgmt ssh.bash", mgmt.hostname, "hostname; whoami", MGMT_SSH_GUIDANCE)
    add_result(results, "maestro -> mgmt ssh.bash", mgmt_res[0], True, mgmt_res[1])

    # Test 2: verifies that the orchestrator can SSH directly to the compute node.
    compute_ssh_res = run_ssh_bash("maestro -> compute ssh.bash", compute.hostname, "hostname; whoami", COMPUTE_SSH_GUIDANCE)
    add_result(results, "maestro -> compute ssh.bash", compute_ssh_res[0], True, compute_ssh_res[1])

    # Test 3: verifies compute-node command transport.
    compute_res = run_command_execute("maestro -> compute command.execute", compute.datacenter_node_id, "hostname; whoami", COMMAND_EXECUTE_GUIDANCE)
    add_result(results, "maestro -> compute command.execute", compute_res[0], True, compute_res[1])

    # Test 4: advisory check for mgmt-node DNS resolution of the compute hostname.
    dns_res = check_dns_from_mgmt(mgmt, compute)
    add_result(results, "mgmt -> compute DNS", dns_res[0], False, dns_res[1])

    # Test 5: advisory check for mgmt-node ICMP reachability to the compute node.
    ping_res = check_ping_from_mgmt(mgmt, compute)
    add_result(results, "mgmt -> compute ping", ping_res[0], False, ping_res[1])

    success = True
    for r in results:
        if r[2] and r[1] != True:
            success = False

    print_summary(results)
    print("")

    if success:
        print("OK required direct SSH reachability and command transport work")
    else:
        print("FAIL required direct SSH reachability or command transport failed")

    return success

ssh_wiring_check()
