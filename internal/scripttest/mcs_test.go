// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
)

func TestExecuteMCSEnvironment(t *testing.T) {
	assets, err := dbtest.PostgresConfig(false)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	writeFixture(t, root, "tests/cluster.toml", `[[node]]
id = "node1"
serial = "S1"
[[node]]
id = "node2"
partitions = ["gpu", "batch"]
scontrol_state = ["IDLE", "DRAIN"]
reason = "seeded"
[[node]]
id = "node3"
[[reservation]]
name = "maint"
nodes = ["node3"]
`)
	writeFixture(t, root, "tests/mcs_test.star", `load("maestro_test", "test", "assert")

NODES = """
def read(node_id):
    '''Read a node's Slurm state.

    Args:
        node_id: string, node to read.
    '''
    node = slurm.get_node_by_key(node_id, wait_for_sync=False)
    return {"state": node.scontrol_state, "reason": node.reason}

def read_synced(node_id):
    '''Read a node's Slurm state after a Slurm sync.

    Args:
        node_id: string, node to read.
    '''
    return slurm.get_node_by_key(node_id, wait_for_sync=True).scontrol_state

register_workflow(read_synced)

def drain(node_id, reason):
    '''Drain a node.

    Args:
        node_id: string, node to drain.
        reason: string, drain reason.
    '''
    slurm.drain_node(node_id, reason)

def run(cmd, node_id="", hostname=""):
    '''Run a command on a node.

    Args:
        cmd: string, command to run.
    Kwargs:
        node_id: string, node to target.
        hostname: string, hostname to target.
    '''
    result = command.execute(node_id, cmd, hostname=hostname)
    return {"stdout": result.stdout, "exit_code": result.exit_code}

def reserve(node_id, reservation):
    '''Add a node to a reservation.

    Args:
        node_id: string, node to add.
        reservation: string, reservation to add it to.
    '''
    slurm.add_node_to_reservation(node_id, reservation)

def drain_unsynced(node_id):
    '''Drain a node without waiting for a Slurm sync.

    Args:
        node_id: string, node to drain.
    '''
    slurm.bulk_drain([node_id], "unsynced", wait_for_sync=False)

def stale(node_id):
    '''Read whether a node's Slurm row is stale.

    Args:
        node_id: string, node to read.
    '''
    return slurm.get_node_by_key(node_id, wait_for_sync=False).stale

def secret_env(host):
    '''Run a script whose environment names a tenant secret.

    Args:
        host: string, host to run on.
    '''
    return ssh.bash(host, "true", env={"TOKEN": "{secret:TOKEN}"}).exit_code
"""

GPU_FAULT = """
id = "gpu-fault"
initial_state = "triage"

[node_state]
slurm_state = "drained"
drain_reason = "xid 149"

[[node_state.fault]]
id = "gpu.xid_149"

[[action]]
name = "gpu reset"
kind = "repair.gpu_reset"
from = ["triage"]
to = "recovered"
commands_any = ["nvidia-smi -r"]
require_faults = ["gpu.xid_149"]

[action.on_success]
clear_faults = ["gpu.xid_149"]
drain_reason = "gpu reset"
"""

SCENARIO = """
id = "injected"
initial_state = "triage"

[node_state]
slurm_state = "drained"
drain_reason = "injected"

[commands]
"inline-check" = "sample"

[[sample]]
command = "inline-check"
path = "scenarios/probe.json"
"""

# A tenant config sets keys the harness overrides and SSH settings it replaces.
TENANT_CONFIG = """
[modules.ssh]
user = "maestro"
known_hosts_file = "/nonexistent/known_hosts"

[modules.command]
default_timeout = "1m"

[modules.slurm]
sync_interval = "5m"
"""

def test_mcs():
    cluster = test.mcs(cluster="cluster.toml")
    env = test.environment(scripts={"nodes.star": NODES}, mcs=cluster, config=TENANT_CONFIG)
    assert.eq(env.call("nodes.star", "read", args={"node_id": "node2"}).value, {"state": ["IDLE", "DRAIN"], "reason": "seeded"})

    env.call("nodes.star", "drain", args={"node_id": "node1", "reason": "gpu fault"})
    node = cluster.node("S1")
    assert.eq([node.id, node.state, node.reason, node.partitions], ["node1", ["IDLE", "DRAIN"], "gpu fault", ["batch"]])

    cluster.scontrol("update nodename=node1 state=RESUME")
    assert.eq(env.call("nodes.star", "read", args={"node_id": "node1"}).value["state"], ["IDLE"])
    assert.fails(lambda: cluster.scontrol("update nodename=S1 state=DRAIN"), "Invalid node name specified")
    assert.eq(cluster.node("node2").partitions, ["batch", "gpu"])

    cluster.inject("node1", SCENARIO)
    assert.eq(env.call("nodes.star", "read", args={"node_id": "node1"}).value, {"state": ["IDLE", "DRAIN"], "reason": "injected"})
    assert.eq(env.call("nodes.star", "run", args={"node_id": "S1", "cmd": "inline-check"}).value["stdout"], "sampled\n")

    cluster.on_command("S1", "gpu-probe", [{"disconnect": True}, {"stdout": "probe failed\n", "exit_code": 3}])
    assert.eq(env.call("nodes.star", "run", args={"node_id": "S1", "cmd": "gpu-probe --all"}).value, {"stdout": "probe failed\n", "exit_code": 3})
    assert.eq(env.call("nodes.star", "run", args={"hostname": "node1", "cmd": "gpu-probe"}).value["exit_code"], 3)
    cluster.on_command("S1", "unreachable", [{"disconnect": True}])
    assert.fails(lambda: env.call("nodes.star", "run", args={"node_id": "S1", "cmd": "unreachable"}), "failed to launch command idempotently")
    assert.eq(env.call("nodes.star", "run", args={"node_id": "node2", "cmd": "hostname"}).value, {"stdout": "node2\n", "exit_code": 0})
    cluster.on_command("node2", "tie-", [{"stdout": "tie\n"}])
    cluster.on_command("node2", "prob", [{"stdout": "prob\n"}])
    assert.eq(env.call("nodes.star", "run", args={"node_id": "node2", "cmd": "tie-probe"}).value["stdout"], "prob\n")

    cluster.on_command("mcs-scontrol", "update state=DRAIN", [{"stderr": "slurm_update error: Invalid node name specified", "exit_code": 1}])
    assert.fails(lambda: env.call("nodes.star", "drain", args={"node_id": "node2", "reason": "again"}), "Invalid node name specified")
    cluster.inject("node2", "scenarios/sampled.toml")
    assert.eq(env.call("nodes.star", "run", args={"node_id": "node2", "cmd": "sample-check"}).value["stdout"], "sampled\n")

    assert.eq(test.mcs(cluster='[[node]]\nid = "n"\n[[fault]]\nnode = "n"\nscenario = "scenarios/drained"\n').node("n").state, ["IDLE", "DRAIN"])
    injected = test.mcs(cluster='[[node]]\nid = "n"\n')
    injected.inject("n", "scenarios/drained")
    assert.eq([injected.node("n").state, injected.node("n").reason], [["IDLE", "DRAIN"], "from a scenario directory"])
    assert.fails(lambda: test.mcs(cluster='[[node]]\nid = "n"\n[[fault]]\nnode = "n"\n'), 'fault scenario is required for node "n"')
    assert.fails(lambda: test.mcs(cluster='[[node]]\nid = "n"\n[[fault]]\nnode = "n"\nscenario = "outside.toml"\n'), "path escapes repository")
    assert.fails(lambda: test.mcs(cluster='[[node]]\nid = "n"\n[[fault]]\nnode = "n"\nscenario = "scenarios/linked"\n'), "path escapes repository")
    assert.fails(lambda: cluster.inject("node1", "scenarios/linked"), "path escapes repository")
    assert.fails(lambda: cluster.inject("node1", 'id = "escape"\ninitial_state = "triage"\n[[sample]]\ncommand = "x"\npath = "outside.toml"\n'), "path escapes repository")
    assert.fails(lambda: cluster.node("missing"), 'MCS node "missing" not found')
    assert.fails(lambda: cluster.on_command("node1", "x", [{"exit": 1}]), "unknown response field")
    assert.fails(lambda: test.environment(scripts={"nodes.star": NODES}, mcs=cluster), "already serves")
    assert.fails(lambda: test.environment(scripts={"nodes.star": NODES}, mcs=test.mcs(cluster="cluster.toml"), mock_db=True), "remove mock_db")

    cluster.inject("node3", GPU_FAULT)
    assert.eq(cluster.node("node3").reason, "xid 149")
    assert.eq(cluster.command("node3", "nvidia-smi -r").exit_code, 0)
    assert.eq(cluster.node("node3").reason, "gpu reset")

    cluster.queued_job_pressure(True)
    cluster.scontrol("update nodename=node1 state=RESUME")
    assert.fails(lambda: env.call("nodes.star", "reserve", args={"node_id": "node1", "reservation": "maint"}), "Requested nodes are busy")

    assert.eq(env.call("nodes.star", "stale", args={"node_id": "node2"}).value, False)

    def mark_stale(call):
        env.sql.execute("update slurm_nodes set stale = true where node_id = 'node2'")

    env.on_activity("slurm/get_node_by_key", mark_stale)
    assert.eq(env.call("nodes.star", "stale", args={"node_id": "node2"}).value, True)

    commands = []
    env.on_activity("ssh/bash", lambda call: commands.append(call.attempt))
    cluster.scontrol("update nodename=node1 state=RESUME")
    assert.true(len(commands) > 0)

    # The tenant config's [secrets] table reaches activities, as in production.
    assert.fails(lambda: env.call("nodes.star", "secret_env", args={"host": "node1"}), "secret TOKEN not found")
    secret_env = test.environment(scripts={"nodes.star": NODES}, mcs=test.mcs(cluster="cluster.toml"), config=[TENANT_CONFIG, '[secrets]\nTOKEN = "fake"\n'])
    assert.eq(secret_env.call("nodes.star", "secret_env", args={"host": "node1"}).value, 0)

    # A long sync interval keeps a change made without waiting stale until a sync.
    held_cluster = test.mcs(cluster="cluster.toml", sync_interval="1h")
    held = test.environment(scripts={"nodes.star": NODES}, mcs=held_cluster, config=TENANT_CONFIG)
    held.call("nodes.star", "drain_unsynced", args={"node_id": "node2"})
    assert.eq(held.call("nodes.star", "stale", args={"node_id": "node2"}).value, True)

    # A sync a script started holds at a callback once it has written, until the
    # test thread waits. A sync the test starts then queues behind it.
    last_update = "select max(updated_at)::text as at from slurm_nodes"
    before = held.sql.query(last_update)
    held.on_activity("slurm/record_seen_nodes_from_sync", lambda call: None)
    held.start("nodes.star", "read_synced", args={"node_id": "node1"})
    for _ in range(100000):
        if held.sql.query(last_update) != before:
            break
    assert.true(held.sql.query(last_update) != before, "the script's sync never wrote")
    held_cluster.scontrol("update nodename=node1 state=DRAIN reason=held")
    assert.eq(held.call("nodes.star", "read", args={"node_id": "node1"}).value, {"state": ["IDLE", "DRAIN"], "reason": "held"})
    assert.fails(lambda: test.mcs(cluster="cluster.toml", sync_interval="soon"), "sync_interval")
`)
	writeFixture(t, root, "tests/scenarios/sampled.toml", `id = "sampled"
initial_state = "triage"

[commands]
"sample-check" = "sample"

[[sample]]
command = "sample-check"
path = "probe.json"
`)
	writeFixture(t, root, "tests/scenarios/drained/config.toml", `id = "drained"
initial_state = "triage"

[node_state]
slurm_state = "drained"
drain_reason = "from a scenario directory"
`)
	writeFixture(t, root, "tests/scenarios/probe.json", `{"stdout": "sampled\n"}`)
	outside := t.TempDir()
	writeFixture(t, outside, "scenario.toml", "id = \"outside\"\ninitial_state = \"triage\"\n")
	if err = os.Symlink(filepath.Join(outside, "scenario.toml"), filepath.Join(root, "tests/outside.toml")); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(root, "tests/scenarios/linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(filepath.Join(outside, "scenario.toml"), filepath.Join(root, "tests/scenarios/linked/config.toml")); err != nil {
		t.Fatal(err)
	}
	// The environment logs from many goroutines; a file takes concurrent writes.
	logPath := filepath.Join(t.TempDir(), "log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	err = Execute(t.Context(), Case{File: "tests/mcs_test.star", Name: "test_mcs", Timeout: 2 * time.Minute},
		Execution{Root: root, Directory: t.TempDir(), PostgreSQLBinaries: assets.BinariesPath, Log: logFile})
	if err != nil {
		log, _ := os.ReadFile(logPath)
		t.Fatalf("%v\n%s", err, log)
	}
}
