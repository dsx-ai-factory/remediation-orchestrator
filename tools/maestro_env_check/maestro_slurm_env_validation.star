# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

# Remediation Orchestrator setup check — copy this whole block and paste it into the REPL at
#   /debug/repl on your deployment
# and submit. Verifies noderegistry, slurm, and the ssh+sg+sudo path.

# Each probe step runs as a separate ssh.bash so we get unambiguous per-step
# PASS/FAIL. The orchestrator auto-wraps every command in `sg <group> -c ...`.
#   id                 -- ssh reachability + svc account + group membership
#   sudo -n id         -- passwordless sudo to root (`sudo systemctl ...` etc.)
#   sudo -n -u <self>  -- sudo to a target user (`sudo -u svc-... bash -c ...`).
#                         Sudoers granting `(root)` only passes step 2 but FAILs step 3.
PROBE_STEPS = [
    ("id", "id"),
    ("sudo -n id", "sudo -n id"),
    ("sudo -n -u me", "sudo -n -u svc-maestro-ssh-sudo id"),
]

def short(s):
    s = s.strip()

    # `id`-style output: keep just `uid=N(name)`, drop the giant groups list.
    if s.startswith("uid="):
        sp = s.find(" ")
        return s[:sp] if sp > 0 else s
    return s[:160]

def pad(s, n):
    return (s + " " * n)[:n]

def probe_node(label, node):
    print("--- {} canary: {} (cluster={}) ---".format(label, node.hostname, node.cluster_id))
    failures = []
    for step_label, cmd in PROBE_STEPS:
        res = ssh.bash(node.hostname, cmd)
        if res.exit_code == 0:
            line = res.stdout.splitlines()[0] if res.stdout else "ok"
            print("  PASS  {}  {}".format(pad(step_label, 14), short(line)))
        else:
            msg = ""
            if res.stderr:
                ls = res.stderr.strip().splitlines()
                if ls:
                    msg = ls[-1]
            print("  FAIL  {}  {}".format(pad(step_label, 14), short(msg)))
            failures.append(step_label)
    return failures

def maestro_check():
    # Pick one mgmt + one compute canary. Hostname filter is partial-match,
    # so "mgmt" finds e.g. aws-pdx-slurm-1-mgmt-01.
    mgmt = None
    for n in noderegistry.list_nodes(hostname = "mgmt"):
        mgmt = n
        break
    compute = None
    for n in noderegistry.list_nodes(sync_status = "current"):
        if "mgmt" not in n.hostname:
            compute = n
            break

    if mgmt == None and compute == None:
        print("FAIL  noderegistry empty -- run the scriptnoderegistrypopulator workflow")
        return

    slurm_nodes = list(slurm.get_nodes(wait_for_sync = False))
    print("slurm.get_nodes(): {} node(s)".format(len(slurm_nodes)))
    print("")

    all_failures = []
    if mgmt != None:
        for f in probe_node("mgmt   ", mgmt):
            all_failures.append(("mgmt", f))
    else:
        print("WARN  no mgmt node found in noderegistry (filter `hostname=mgmt`)")
    print("")
    if compute != None:
        for f in probe_node("compute", compute):
            all_failures.append(("compute", f))
    else:
        print("WARN  no compute node found in noderegistry")
    print("")

    if all_failures:
        print("FAIL  the following step(s) failed:")
        for node_label, step in all_failures:
            print("  - {}: {}".format(node_label, step))
    else:
        print("OK  all probes passed on probed nodes")

maestro_check()
