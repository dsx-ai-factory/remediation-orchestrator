// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripttest

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/shellquote"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

const groupRenderPingGate = "scontrol ping >/dev/null || { echo 'controller unavailable'; exit 99; }\n"

// groupRenderMove is one group the way moveScript sends it: fixed text that
// reads the node and destination from the args, shifted off after the group
const groupRenderMove = "(\n" +
	"  hostname >/dev/null\n" +
	"  scontrol update state=DRAIN nodename=\"$1\" reason=moving || { echo 'drain failed'; exit 1; }\n" +
	"  scontrol update reservation=source nodes-=\"$1\" || { echo 'remove failed'; exit 2; }\n" +
	"  scontrol update reservation=\"$2\" nodes+=\"$1\" || { echo 'add failed'; exit 3; }\n" +
	"  scontrol update state=RESUME nodename=\"$1\" || { echo 'resume failed'; exit 4; }\n" +
	")\necho \"group $1 exit=$?\"\nshift 2\n"

// groupRenderScript is the ping gate and one move group per node, sent with the
// args line ssh.bash writes
func groupRenderScript(nodes ...string) string {
	var args []string
	for _, node := range nodes {
		args = append(args, node, "destination")
	}
	return shellquote.Join("set --", args) + "\n" + groupRenderPingGate + strings.Repeat(groupRenderMove, len(nodes))
}

func newGroupRenderHarness(t *testing.T) *mcsCluster {
	t.Helper()
	cluster := mcs.NewClusterState()
	cluster.SetClockForTest(func() time.Time { return time.Unix(1_700_000_000, 0) })
	mcsrender.RegisterDefaults(cluster)
	if err := cluster.CloneSlurmState(
		[]mcs.NodeState{{ID: "node-01"}, {ID: "node-02"}, {ID: "keeper"}},
		[]mcs.Reservation{
			{Name: "source", Nodes: map[string]bool{"node-01": true, "node-02": true, "keeper": true}},
			{Name: "destination", Nodes: map[string]bool{"keeper": true}},
		},
	); err != nil {
		t.Fatal(err)
	}
	return newRenderHarness(t, cluster)
}

func groupRenderNodes(cluster *mcs.ClusterState) []mcs.NodeState {
	nodes := cluster.ListNodes()
	slices.SortFunc(nodes, func(a, b mcs.NodeState) int { return strings.Compare(a.ID, b.ID) })
	return nodes
}

type groupedRenderCall struct {
	command  string
	sequence int
}

func readGroupedRenderCall(t *testing.T, args starlark.Tuple) groupedRenderCall {
	t.Helper()
	call := renderCallStruct(t, args)
	commandValue := renderCallAttr(t, call, "command")
	command, ok := starlark.AsString(commandValue)
	if !ok {
		t.Fatalf("call.command type = %s, want string", commandValue.Type())
	}
	sequence, err := starlark.AsInt32(renderCallAttr(t, call, "sequence"))
	if err != nil {
		t.Fatal(err)
	}
	return groupedRenderCall{command: command, sequence: sequence}
}

func registerGroupedRenderer(t *testing.T, harness *mcsCluster, handler starlark.Callable) {
	t.Helper()
	args := starlark.Tuple{starlark.String(simcore.ControlNode), starlark.String("scontrol update"), handler}
	if _, err := harness.onRender(nil, nil, args, nil); err != nil {
		t.Fatal(err)
	}
}

func TestGroupedRenderRouteCustomFailureStopsOnlyItsGroup(t *testing.T) {
	harness := newGroupRenderHarness(t)
	var calls []groupedRenderCall
	registerGroupedRenderer(t, harness, starlark.NewBuiltin("group_renderer", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		call := readGroupedRenderCall(t, args)
		calls = append(calls, call)
		if call.command != "scontrol update state=DRAIN nodename=node-01 reason=moving" {
			return starlark.None, nil
		}
		return renderTestResponse(t, starlark.StringDict{
			"stdout": starlark.String("custom drain\n"), "stderr": starlark.String("refused\n"), "exit_code": starlark.MakeInt(5),
		}), nil
	}))
	script := groupRenderScript("node-01", "node-02")
	result := harness.HandleCommand(simcore.ControlNode, script)
	if result.Stdout != "custom drain\ndrain failed\ngroup node-01 exit=1\ngroup node-02 exit=0\n" || result.Stderr != "refused\n" || result.ExitCode != 0 {
		t.Fatalf("result = %+v", result)
	}
	if len(calls) != 5 {
		t.Errorf("renderer calls = %v, want first drain and all four updates in the second group", calls)
	}
	for _, call := range calls {
		if call.sequence != 1 {
			t.Errorf("callback sequence = %d, want outer invocation 1", call.sequence)
		}
	}
	first, _ := harness.cluster.GetNode("node-01")
	second, _ := harness.cluster.GetNode("node-02")
	if !first.SlurmFlags[mcs.SlurmFlagDrain] || !first.Reservations["source"] || first.Reservations["destination"] {
		t.Errorf("first group continued after its overridden failure: %+v", first)
	}
	if !second.Reservations["destination"] || second.Reservations["source"] || second.SlurmFlags[mcs.SlurmFlagDrain] {
		t.Errorf("second group did not complete: %+v", second)
	}
}

func TestGroupedRenderRouteMatchesCanonicalPrimitive(t *testing.T) {
	harness := newGroupRenderHarness(t)
	var calls []groupedRenderCall
	handler := starlark.NewBuiltin("quoted_group_renderer", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		calls = append(calls, readGroupedRenderCall(t, args))
		if renderCallAttr(t, renderCallStruct(t, args), "nodes").(*starlark.Dict).Len() != 0 {
			t.Fatal("grouped callback lost the explicit empty scope")
		}
		return renderTestResponse(t, starlark.StringDict{"stdout": starlark.String("quoted match\n")}), nil
	})
	if _, err := harness.onRender(nil, nil,
		starlark.Tuple{starlark.String(simcore.ControlNode), starlark.String("state=DRAIN"), handler, starlark.NewList(nil)}, nil); err != nil {
		t.Fatal(err)
	}
	script := groupRenderScript("node-01", "node-02")
	result := harness.HandleCommand(simcore.ControlNode, script)
	if result.Stdout != "quoted match\ngroup node-01 exit=0\nquoted match\ngroup node-02 exit=0\n" || result.ExitCode != 0 {
		t.Fatalf("quoted route result = %+v", result)
	}
	want := []groupedRenderCall{
		{command: "scontrol update state=DRAIN nodename=node-01 reason=moving", sequence: 1},
		{command: "scontrol update state=DRAIN nodename=node-02 reason=moving", sequence: 1},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("quoted route calls = %v, want %v", calls, want)
	}
	for _, name := range []string{"node-01", "node-02"} {
		node, _ := harness.cluster.GetNode(name)
		if !node.Reservations["destination"] || node.Reservations["source"] || node.SlurmFlags[mcs.SlurmFlagDrain] {
			t.Errorf("quoted callback changed script completion for %s: %+v", name, node)
		}
	}
	const next = "scontrol update state='DRAIN' nodename='node-01' reason='next'"
	if result := harness.HandleCommand(simcore.ControlNode, next); result.ExitCode != 0 {
		t.Fatal(result)
	}
	if len(calls) != 3 || calls[2] != (groupedRenderCall{command: "scontrol update state=DRAIN nodename=node-01 reason=next", sequence: 2}) {
		t.Errorf("next matching SSH command did not advance the route sequence: %v", calls)
	}
}

func TestGroupedRenderRouteReservesOnlyTheCanonicalText(t *testing.T) {
	harness := newGroupRenderHarness(t)
	var calls []groupedRenderCall
	handler := starlark.NewBuiltin("sent_text_renderer", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		calls = append(calls, readGroupedRenderCall(t, args))
		return starlark.None, nil
	})
	if _, err := harness.onRender(nil, nil,
		starlark.Tuple{starlark.String(simcore.ControlNode), starlark.String(`nodename="$1"`), handler, starlark.NewList(nil)}, nil); err != nil {
		t.Fatal(err)
	}
	script := groupRenderScript("node-01")
	if result := harness.HandleCommand(simcore.ControlNode, script); result.ExitCode != 0 {
		t.Fatalf("script result = %+v", result)
	}
	if len(calls) != 0 {
		t.Fatalf("a route for the sent text ran on a script primitive: %v", calls)
	}
	const next = `run() { scontrol update state=DRAIN nodename="$1" reason=next; }; run 'node-01'`
	if result := harness.HandleCommand(simcore.ControlNode, next); result.ExitCode != 0 {
		t.Fatal(result)
	}
	want := []groupedRenderCall{{command: "scontrol update state=DRAIN nodename=node-01 reason=next", sequence: 1}}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("calls = %v, want %v: the script reserved a turn it never took", calls, want)
	}
}

func TestGroupedRenderRouteKeepsStaticWholeScriptInterception(t *testing.T) {
	harness := newGroupRenderHarness(t)
	before := groupRenderNodes(harness.cluster)
	calls := 0
	registerGroupedRenderer(t, harness, starlark.NewBuiltin("group_renderer", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
		calls++
		return starlark.None, nil
	}))
	response := renderTestResponse(t, starlark.StringDict{"stdout": starlark.String("static response\n"), "exit_code": starlark.MakeInt(17)})
	if _, err := harness.onCommand(nil, nil, starlark.Tuple{
		starlark.String(simcore.ControlNode), starlark.String("scontrol update"), starlark.NewList([]starlark.Value{response}),
	}, nil); err != nil {
		t.Fatal(err)
	}
	script := groupRenderScript("node-01", "node-02")
	result := harness.HandleCommand(simcore.ControlNode, script)
	if result.Stdout != "static response\n" || result.ExitCode != 17 || result.Stderr != "" {
		t.Errorf("result = %+v, want static whole-script response", result)
	}
	if calls != 0 || !reflect.DeepEqual(before, groupRenderNodes(harness.cluster)) {
		t.Error("static exact-tie route did not bypass MCS and the renderer")
	}
}

func TestRenderRouteCommandTextBoundary(t *testing.T) {
	const primitive = "probe 'quoted value'"
	const command = primitive + " >/dev/null || { echo 'failed'; exit 1; }"
	const canonical = primitive + " >/dev/null || { echo failed; exit 1; }"
	for _, tc := range []struct {
		name     string
		grouped  bool
		pattern  string
		commands []string
		stdout   string
	}{
		{name: "direct full command", pattern: command, commands: []string{canonical}, stdout: "rendered\n"},
		{name: "grouped full command", grouped: true, pattern: command},
		{name: "direct primitive pattern", pattern: primitive, commands: []string{canonical}, stdout: "rendered\n"},
		{name: "grouped primitive pattern", grouped: true, pattern: primitive, commands: []string{primitive}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newRenderHarness(t, mcs.NewClusterState("node-01"))
			var commands []string
			handler := starlark.NewBuiltin("render", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
				commands = append(commands, readGroupedRenderCall(t, args).command)
				return renderTestResponse(t, starlark.StringDict{"stdout": starlark.String("rendered\n")}), nil
			})
			if _, err := harness.onRender(nil, nil, starlark.Tuple{starlark.String("node-01"), starlark.String(tc.pattern), handler}, nil); err != nil {
				t.Fatal(err)
			}
			input := command
			if tc.grouped {
				input = shellquote.Join("set --", []string{"quoted value"}) + "\n(\nprobe \"$1\" >/dev/null || { echo 'failed'; exit 1; }\n)\n"
			}
			result := harness.HandleCommand("node-01", input)
			if !slices.Equal(commands, tc.commands) {
				t.Errorf("rendered commands = %q, want %q", commands, tc.commands)
			}
			if result.ExitCode != 0 || result.Stdout != tc.stdout || result.Stderr != "" {
				t.Errorf("result = %+v, want stdout %q and successful exit", result, tc.stdout)
			}
		})
	}
}

func TestGroupedRenderRoutesMatchEachPrimitive(t *testing.T) {
	harness := newGroupRenderHarness(t)
	baseline := newGroupRenderHarness(t)
	var calls []string
	for _, pattern := range []string{"state=DRAIN", "state=RESUME", "scontrol update"} {
		handler := starlark.NewBuiltin("render", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
			call := readGroupedRenderCall(t, args)
			calls = append(calls, pattern+": "+call.command)
			if call.sequence != 1 {
				t.Errorf("sequence = %d, want 1", call.sequence)
			}
			if pattern == "state=DRAIN" || pattern == "scontrol update" {
				return starlark.None, nil
			}
			return renderTestResponse(t, starlark.StringDict{"stdout": starlark.String("resumed\n")}), nil
		})
		if _, err := harness.onRender(nil, nil, starlark.Tuple{starlark.String(simcore.ControlNode), starlark.String(pattern), handler}, nil); err != nil {
			t.Fatal(err)
		}
	}
	script := groupRenderScript("node-01")
	result := harness.HandleCommand(simcore.ControlNode, script)
	if result.ExitCode != 0 || result.Stdout != "resumed\ngroup node-01 exit=0\n" || result.Stderr != "" {
		t.Fatalf("multi-route result = %+v", result)
	}
	want := []string{
		"scontrol update: scontrol update state=DRAIN nodename=node-01 reason=moving",
		"state=DRAIN: scontrol update state=DRAIN nodename=node-01 reason=moving",
		"scontrol update: scontrol update reservation=source nodes-=node-01",
		"scontrol update: scontrol update reservation=destination nodes+=node-01",
		"scontrol update: scontrol update state=RESUME nodename=node-01",
		"state=RESUME: scontrol update state=RESUME nodename=node-01",
	}
	if !slices.Equal(calls, want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	if got := baseline.HandleCommand(simcore.ControlNode, script); got.ExitCode != 0 {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(groupRenderNodes(harness.cluster), groupRenderNodes(baseline.cluster)) {
		t.Fatal("multiple render routes changed the script's state effects")
	}
	for _, name := range []string{"source", "destination"} {
		got, _ := harness.cluster.GetReservation(name)
		want, _ := baseline.cluster.GetReservation(name)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("reservation %s = %+v, want %+v", name, got, want)
		}
	}
}

func TestRenderRoutesChainWithoutRepeatingEffects(t *testing.T) {
	for _, outcome := range []string{"response", "decline", "error"} {
		t.Run(outcome, func(t *testing.T) {
			cluster := mcs.NewClusterState("node-1", "node-2", "node-3")
			scenario, err := mcs.ParseScenarioConfig([]byte(`
id = "route-chain"
initial_state = "ready"
[[action]]
name = "probe"
kind = "observation.command"
from = ["ready"]
to = "ready"
record_attempt = "probe"
`))
			if err != nil {
				t.Fatal(err)
			}
			if err := cluster.InjectScenario("node-1", scenario); err != nil {
				t.Fatal(err)
			}
			goCalls := 0
			cluster.RegisterRenderer(mcs.ActionObservation, func(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
				goCalls++
				return mcs.CommandResponse{Stdout: "Go"}, true, nil
			})
			harness := newRenderHarness(t, cluster)
			var calls []string
			for _, pattern := range []string{"robe", "probe beta", "beta", "probe"} {
				handler := starlark.NewBuiltin("render", func(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
					calls = append(calls, pattern)
					call := renderCallStruct(t, args)
					attempts := renderCallAttr(t, call, "node", "attempts").(*starlark.Dict)
					value, _, err := attempts.Get(starlark.String("probe"))
					if err != nil || value != starlark.MakeInt(1) {
						t.Fatalf("attempts = %v, error = %v; want one effect and an unmodified snapshot", value, err)
					}
					if err := attempts.SetKey(starlark.String("probe"), starlark.MakeInt(99)); err != nil {
						t.Fatal(err)
					}
					nodes := renderCallAttr(t, call, "nodes").(*starlark.Dict)
					if pattern == "probe beta" {
						if nodes.Len() != 1 {
							t.Fatalf("selected scope = %v", nodes)
						}
						if _, found, _ := nodes.Get(starlark.String("node-2")); !found {
							t.Fatal("selected node missing")
						}
						return starlark.None, nil
					}
					if pattern == "probe" {
						if nodes.Len() != 0 {
							t.Fatalf("empty scope = %v", nodes)
						}
						switch outcome {
						case "response":
							return starlark.NewDict(0), nil
						case "error":
							return nil, fmt.Errorf("route failed")
						}
					} else if nodes.Len() != 3 {
						t.Fatalf("whole-cluster scope = %v", nodes)
					}
					return starlark.None, nil
				})
				var scope starlark.Value = starlark.None
				switch pattern {
				case "probe beta":
					scope = starlark.NewList([]starlark.Value{starlark.String("node-2")})
				case "probe":
					scope = starlark.NewList(nil)
				}
				if _, err := harness.onRender(nil, nil, starlark.Tuple{starlark.String("node-1"), starlark.String(pattern), handler, scope}, nil); err != nil {
					t.Fatal(err)
				}
			}
			result := harness.HandleCommand("node-1", "probe beta")
			wantCalls := []string{"probe beta", "probe"}
			if outcome == "decline" {
				wantCalls = append(wantCalls, "beta", "robe")
				if goCalls != 1 || result.Stdout != "Go" {
					t.Fatalf("fallback calls = %d, result = %+v", goCalls, result)
				}
			} else if goCalls != 0 {
				t.Fatal("response or error fell through to Go")
			}
			if outcome == "error" {
				if result.ExitCode != 1 || !strings.Contains(result.Stderr, "route failed") || len(harness.test.assertions) != 1 {
					t.Fatalf("callback error was not reported: %+v", result)
				}
			} else if result.ExitCode != 0 {
				t.Fatal(result)
			}
			if !slices.Equal(calls, wantCalls) {
				t.Fatalf("calls = %v, want %v", calls, wantCalls)
			}
			node, _ := cluster.GetNode("node-1")
			if node.Attempts["probe"] != 1 {
				t.Fatalf("command applied %d times", node.Attempts["probe"])
			}
		})
	}
}

func TestRenderScopeMatchesPrimitive(t *testing.T) {
	cluster := newRenderHarness(t, mcs.NewClusterState("node-1", "node-2", "node-3"))
	routes := []commandRenderRoute{
		{substring: "fleet-report", renderer: &commandRenderer{}},
		{substring: "probe", renderer: &commandRenderer{snapshotNodeIDs: []string{}}},
		{substring: "rack", renderer: &commandRenderer{snapshotNodeIDs: []string{"node-3", "node-2"}}},
		{substring: "pair", renderer: &commandRenderer{snapshotNodeIDs: []string{"node-1", "node-2"}}},
	}
	for _, tc := range []struct {
		command string
		matched bool
		want    []string
	}{
		{command: "probe", matched: true, want: []string{}},
		{command: "rack probe", matched: true, want: []string{"node-2", "node-3"}},
		{command: "rack pair probe", matched: true, want: []string{"node-1", "node-2", "node-3"}},
		{command: "fleet-report", matched: true},
		{command: "fleet-report probe", matched: true},
		{command: "hostname"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			renderer, scope := cluster.selectCommandRenderer("node-1", tc.command, routes)
			if (renderer != nil) != tc.matched || !reflect.DeepEqual(scope, tc.want) {
				t.Fatalf("renderer present = %v, snapshot scope = %#v; want %v, %#v", renderer != nil, scope, tc.matched, tc.want)
			}
		})
	}
}
