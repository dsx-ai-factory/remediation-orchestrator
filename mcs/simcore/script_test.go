// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"errors"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
)

const update = "timeout 180 sudo $(which scontrol) update "

// moveGroup is one node's group as a caller composes it: protect, strip r1, add
// dest, resume, each stopping the group with its own index
func moveGroup(node, dest, finalReason string) string {
	final := "state='RESUME' nodename='" + node + "'"
	if finalReason != "" {
		final = "state='DRAIN' nodename='" + node + "' reason=" + shellQuote(finalReason)
	}
	return strings.Join([]string{
		"(",
		"  " + update + "state='DRAIN' nodename='" + node + "' reason='[M] test move' || { echo 'drain failed'; exit 1; }",
		"  " + update + "reservation='r1' nodes-='" + node + "' || { echo 'remove from r1 failed'; exit 2; }",
		"  " + update + "reservation='" + dest + "' nodes+='" + node + "' || { echo 'add to " + dest + " failed'; exit 3; }",
		"  " + update + final + " || { echo 'final state failed'; exit 4; }",
		")",
		`echo "group ` + node + ` exit=$?"`,
		"",
	}, "\n")
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func scriptCluster(t *testing.T) (*mcs.ClusterState, *ClusterCommandHandler) {
	t.Helper()
	cluster := mcs.NewClusterState()
	mcsrender.RegisterDefaults(cluster)
	// keeper holds each reservation open, since Slurm refuses to empty one
	if err := cluster.CloneSlurmState(
		[]mcs.NodeState{{ID: "n1"}, {ID: "n2"}, {ID: "keeper"}},
		[]mcs.Reservation{
			{Name: "r1", Nodes: map[string]bool{"n1": true, "n2": true, "keeper": true}},
			{Name: "dest", Nodes: map[string]bool{"keeper": true}},
		},
	); err != nil {
		t.Fatalf("seed Slurm state: %v", err)
	}
	return cluster, NewClusterCommandHandler(cluster)
}

func reservationsOf(t *testing.T, cluster *mcs.ClusterState, id string) []string {
	t.Helper()
	node, ok := cluster.GetNode(id)
	if !ok {
		t.Fatalf("node %s missing", id)
	}
	return mcsrender.SlurmReservations(node)
}

func TestScriptGroupAppliesEveryStep(t *testing.T) {
	cluster, handler := scriptCluster(t)
	result := handler.HandleCommand(ControlNode, moveGroup("n1", "dest", ""))
	if result.ExitCode != 0 || result.Stdout != "group n1 exit=0\n" {
		t.Fatalf("result = %+v, want the group's success", result)
	}
	if got := reservationsOf(t, cluster, "n1"); !slices.Equal(got, []string{"dest"}) {
		t.Errorf("n1 reservations = %v, want only dest", got)
	}
	node, _ := cluster.GetNode("n1")
	if got := mcsrender.SlurmStateParts(node); slices.Contains(got, "DRAIN") {
		t.Errorf("n1 state = %v, want the resume applied after the drain", got)
	}
}

func TestScriptHandoffEndsDrainedWithTheReasonAsData(t *testing.T) {
	cluster, handler := scriptCluster(t)
	const reason = "it's \"quoted\" $5 `id`"
	if result := handler.HandleCommand(ControlNode, moveGroup("n1", "dest", reason)); result.ExitCode != 0 {
		t.Fatalf("result = %+v", result)
	}
	node, _ := cluster.GetNode("n1")
	if node.DrainReason != reason || !slices.Contains(mcsrender.SlurmStateParts(node), "DRAIN") {
		t.Errorf("n1 = state %v, reason %q, want drained with %q", mcsrender.SlurmStateParts(node), node.DrainReason, reason)
	}
}

// the add is refused, so the group reports its exit with the node left in no
// reservation, and the next group still runs
func TestScriptAddFailureStrandsTheNodeAndTheNextGroupRuns(t *testing.T) {
	cluster, handler := scriptCluster(t)
	script := moveGroup("n1", "no-such-reservation", "") + moveGroup("n2", "dest", "")
	result := handler.HandleCommand(ControlNode, script)
	want := "add to no-such-reservation failed\ngroup n1 exit=3\ngroup n2 exit=0\n"
	if result.ExitCode != 0 || result.Stdout != want {
		t.Fatalf("result = %+v, want stdout %q", result, want)
	}
	if got := reservationsOf(t, cluster, "n1"); len(got) != 0 {
		t.Errorf("n1 reservations = %v, want none: nothing is put back", got)
	}
	if got := reservationsOf(t, cluster, "n2"); !slices.Equal(got, []string{"dest"}) {
		t.Errorf("n2 reservations = %v, want the second group's move", got)
	}
	if !strings.Contains(result.Stderr, "Requested reservation is invalid") {
		t.Errorf("stderr = %q, want the refused add's error", result.Stderr)
	}
}

func TestScriptStripFailureStopsTheGroupWithItsCode(t *testing.T) {
	_, handler := scriptCluster(t)
	script := strings.Replace(moveGroup("n1", "dest", ""), "reservation='r1' nodes-='n1'", "reservation='ghost' nodes-='n1'", 1)
	result := handler.HandleCommand(ControlNode, script)
	if result.Stdout != "remove from r1 failed\ngroup n1 exit=2\n" {
		t.Fatalf("stdout = %q, want the strip's failure and its exit", result.Stdout)
	}
}

func TestScriptExitStatusSubstitutesIntoEcho(t *testing.T) {
	_, handler := scriptCluster(t)
	script := "(\n  exit 7\n)\necho \"first $?\"\n(\n  " + update + "reservation='r1' nodes-='n1'\n)\necho \"second $?\"\necho 'literal $?'\n"
	result := handler.HandleCommand(ControlNode, script)
	if result.ExitCode != 0 || result.Stdout != "first 7\nsecond 0\nliteral $?\n" {
		t.Fatalf("result = %+v", result)
	}
}

// a simple command is one cluster event, by the text of the argv bash would
// pass
func TestScriptSimpleCommandIsOneEvent(t *testing.T) {
	for _, tc := range []struct{ command, event string }{
		{"hostname", "hostname"},
		{"hostname\n", "hostname"},
		{update + "state=DRAIN nodename='n1' reason=\"plain words\"", `timeout 180 sudo /usr/bin/scontrol update state=DRAIN nodename=n1 reason="plain words"`},
	} {
		_, handler := scriptCluster(t)
		got := handler.HandleCommand(ControlNode, tc.command)
		_, fresh := scriptCluster(t)
		if want := fresh.handleSingleWithRenderer(ControlNode, tc.event, nil); !reflect.DeepEqual(got, want) {
			t.Errorf("HandleCommand(%q) = %+v, want the result of %q: %+v", tc.command, got, tc.event, want)
		}
	}
}

// every construct runs as bash runs it, with each simple command a cluster
// event and nothing run on the host but the text filters
func TestScriptConstructsRunAsBash(t *testing.T) {
	const drain = update + "state='DRAIN' nodename='n1' reason='x'"
	marker := t.TempDir() + "/ran"
	for _, tc := range []struct {
		name, script string
		stdout       string
		exit         int
		reason       string
	}{
		{name: "pipe", script: "(\n  scontrol show node n1 | grep -o '\"hostname\":\"n1\"'\n)\n", stdout: "\"hostname\":\"n1\"\n"},
		{name: "redirect", script: "(\n  " + drain + " > " + marker + "\n)\n", reason: "x"},
		{name: "background", script: "(\n  " + drain + " &\n  wait\n)\n", reason: "x"},
		{name: "substitution", script: "(\n  $(touch " + marker + ")\n)\n"},
		{name: "semicolon", script: "(\n  " + drain + "; echo next\n)\n", stdout: "next\n", reason: "x"},
		{name: "and", script: "(\n  " + drain + " && echo next\n)\n", stdout: "next\n", reason: "x"},
		{name: "or", script: "(\n  " + drain + " || echo skipped\n)\n", reason: "x"},
		{name: "or chain", script: "(\n  false || echo 'a' || echo 'b'\n)\n", stdout: "a\n"},
		{name: "echo expansion", script: "(\n  " + drain + "\n)\necho \"$HOME\"\n", stdout: "/home/testuser\n", reason: "x"},
		{name: "echo two words", script: "echo a b\n", stdout: "a b\n"},
		{name: "reason substitution", script: update + "state=DRAIN nodename=n1 reason=\"$(echo from subst)\"\n", reason: "from subst"},
		{name: "unclosed group", script: "(\n  " + drain + "\n", exit: 2},
		{name: "stray close", script: drain + "\n)\n(\n)\n", exit: 2},
		{name: "braces unspaced", script: "(\n  " + drain + " || {echo 'a'; exit 1;}\n)\n", exit: 2},
		{name: "unterminated", script: "(\n  scontrol update nodename='n1\n)\n", exit: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster, handler := scriptCluster(t)
			result := handler.HandleCommand(ControlNode, tc.script)
			if result.Stdout != tc.stdout || result.ExitCode != tc.exit {
				t.Errorf("result = %+v, want stdout %q and exit %d", result, tc.stdout, tc.exit)
			}
			if tc.exit == 2 && !strings.HasPrefix(result.Stderr, "mcs: syntax error: ") {
				t.Errorf("stderr = %q, want a syntax error", result.Stderr)
			}
			if node, _ := cluster.GetNode("n1"); node.DrainReason != tc.reason {
				t.Errorf("n1 drain reason = %q, want %q", node.DrainReason, tc.reason)
			}
			if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the script reached the host: stat %s = %v", marker, err)
			}
		})
	}
}

const pingGate = "timeout 180 sudo $(which scontrol) ping >/dev/null || { echo 'no slurm controller responding'; exit 99; }\n"

func TestScriptPingAnswersUp(t *testing.T) {
	_, handler := scriptCluster(t)
	result := handler.HandleCommand(ControlNode, "timeout 180 sudo $(which scontrol) ping")
	if result.ExitCode != 0 || !strings.Contains(result.Stdout, "Slurmctld(primary) at "+ControlNode+" is UP") {
		t.Errorf("ping = exit %d %q, want exit 0 and UP", result.ExitCode, result.Stdout)
	}
}

func TestScriptGatedScriptRunsItsGroupsWhenControllersAreUp(t *testing.T) {
	cluster, handler := scriptCluster(t)
	result := handler.HandleCommand(ControlNode, pingGate+moveGroup("n1", "dest", ""))
	if result.ExitCode != 0 || !strings.Contains(result.Stdout, "group n1 exit=0") {
		t.Fatalf("result = exit %d %q, want the group to run", result.ExitCode, result.Stdout)
	}
	if got := reservationsOf(t, cluster, "n1"); !slices.Equal(got, []string{"dest"}) {
		t.Errorf("n1 reservations = %v, want [dest]", got)
	}
}

func TestScriptControllersDownFailsThePingAndRunsNoGroup(t *testing.T) {
	cluster, handler := scriptCluster(t)
	cluster.SetControllersDown(true)
	if result := handler.HandleCommand(ControlNode, "timeout 180 sudo $(which scontrol) ping"); result.ExitCode == 0 {
		t.Errorf("ping exit = 0, want non-zero with every controller down")
	}
	result := handler.HandleCommand(ControlNode, pingGate+moveGroup("n1", "dest", "")+moveGroup("n2", "dest", ""))
	if result.ExitCode != 99 || strings.Contains(result.Stdout, "group ") {
		t.Errorf("result = exit %d %q, want exit 99 and no group line", result.ExitCode, result.Stdout)
	}
	if !strings.Contains(result.Stdout, "no slurm controller responding") {
		t.Errorf("stdout = %q, want the gate message", result.Stdout)
	}
	for _, id := range []string{"n1", "n2"} {
		if got := reservationsOf(t, cluster, id); !slices.Equal(got, []string{"r1"}) {
			t.Errorf("%s reservations = %v, want unmoved [r1]", id, got)
		}
	}
}
