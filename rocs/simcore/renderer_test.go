// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/rocs"
	rocsrender "github.com/dsx-ai-factory/remediation-orchestrator/rocs/render"
	"github.com/dsx-ai-factory/remediation-orchestrator/rocs/simcore"
)

const rendererPingGate = "timeout 180 sudo $(which scontrol) ping >/dev/null || { echo 'controller unavailable'; exit 99; }\n"

func rendererMoveGroup(node, destination string) string {
	return fmt.Sprintf("(\n"+
		"  scontrol update state='DRAIN' nodename='%s' reason='moving' || { echo 'drain failed'; exit 1; }\n"+
		"  scontrol update reservation='source' nodes-='%s' || { echo 'remove failed'; exit 2; }\n"+
		"  scontrol update reservation='%s' nodes+='%s' || { echo 'add failed'; exit 3; }\n"+
		"  scontrol update state='RESUME' nodename='%s' || { echo 'resume failed'; exit 4; }\n"+
		")\necho \"group %s exit=$?\"\n", node, node, destination, node, node, node)
}

func rendererScriptCluster(t *testing.T) (*rocs.ClusterState, *simcore.ClusterCommandHandler) {
	t.Helper()
	cluster := rocs.NewClusterState()
	cluster.SetClockForTest(func() time.Time { return time.Unix(1_700_000_000, 0) })
	rocsrender.RegisterDefaults(cluster)
	if err := cluster.CloneSlurmState(
		[]rocs.NodeState{{ID: "node-01"}, {ID: "node-02"}, {ID: "keeper"}},
		[]rocs.Reservation{
			{Name: "source", Nodes: map[string]bool{"node-01": true, "node-02": true, "keeper": true}},
			{Name: "destination", Nodes: map[string]bool{"keeper": true}},
		},
	); err != nil {
		t.Fatal(err)
	}
	return cluster, simcore.NewClusterCommandHandler(cluster)
}

func sortedRendererNodes(cluster *rocs.ClusterState) []rocs.NodeState {
	nodes := cluster.ListNodes()
	slices.SortFunc(nodes, func(a, b rocs.NodeState) int { return strings.Compare(a.ID, b.ID) })
	return nodes
}

func TestGroupedRendererFallbackMatchesDefault(t *testing.T) {
	success := rendererMoveGroup("node-01", "destination") + rendererMoveGroup("node-02", "destination")
	failedAdd := rendererMoveGroup("node-01", "missing") + rendererMoveGroup("node-02", "destination")
	cleanup := strings.Replace(failedAdd, "echo 'add failed'; exit 3;", "scontrol update reservation=source nodes+=node-01; echo 'cleanup applied'; exit 3;", 1)
	for _, tc := range []struct {
		name             string
		script           string
		controllersDown  bool
		stdout           string
		exitCode         int
		renderCalls      int
		nodeReservations [2][]string
	}{
		{
			name: "ping gate and two successful groups", script: success,
			stdout: "group node-01 exit=0\ngroup node-02 exit=0\n", renderCalls: 9,
			nodeReservations: [2][]string{{"destination"}, {"destination"}},
		},
		{
			name: "failed group leaves next group runnable", script: failedAdd,
			stdout: "add failed\ngroup node-01 exit=3\ngroup node-02 exit=0\n", renderCalls: 7,
			nodeReservations: [2][]string{nil, {"destination"}},
		},
		{
			name: "failure cleanup executes before group exit", script: cleanup,
			stdout: "cleanup applied\ngroup node-01 exit=3\ngroup node-02 exit=0\n", renderCalls: 8,
			nodeReservations: [2][]string{{"source"}, {"destination"}},
		},
		{
			name: "failed ping gate prevents both groups", script: success, controllersDown: true,
			stdout: "controller unavailable\n", exitCode: 99, renderCalls: 1,
			nodeReservations: [2][]string{{"source"}, {"source"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster, handler := rendererScriptCluster(t)
			baseline, original := rendererScriptCluster(t)
			cluster.SetControllersDown(tc.controllersDown)
			baseline.SetControllersDown(tc.controllersDown)
			script := rendererPingGate + tc.script
			var commands []string
			renderer := func(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
				commands = append(commands, ctx.Event.Command)
				if strings.Contains(ctx.Event.Command, "\n") || strings.Contains(ctx.Event.Command, "||") {
					t.Errorf("renderer saw an unparsed script: %q", ctx.Event.Command)
				}
				return rocs.CommandResponse{}, false, nil
			}
			got := handler.HandleCommandWithRendererSelector(simcore.ControlNode, script, func(string) (rocs.RendererFunc, []string) {
				return renderer, nil
			})
			want := original.HandleCommand(simcore.ControlNode, script)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("fallback result = %+v, default result = %+v", got, want)
			}
			if got.Stdout != tc.stdout || got.ExitCode != tc.exitCode {
				t.Fatalf("result = %+v, want stdout %q and exit %d", got, tc.stdout, tc.exitCode)
			}
			if len(commands) != tc.renderCalls {
				t.Errorf("rendered %d primitives, want %d: %v", len(commands), tc.renderCalls, commands)
			}
			if !reflect.DeepEqual(sortedRendererNodes(cluster), sortedRendererNodes(baseline)) {
				t.Errorf("fallback and default paths produced different node states")
			}
			for _, name := range []string{"source", "destination"} {
				actual, _ := cluster.GetReservation(name)
				expected, _ := baseline.GetReservation(name)
				if !reflect.DeepEqual(actual, expected) {
					t.Errorf("reservation %s: fallback = %+v, default = %+v", name, actual, expected)
				}
			}
			for i, name := range []string{"node-01", "node-02"} {
				node, _ := cluster.GetNode(name)
				if actual := rocsrender.SlurmReservations(node); len(actual) != len(tc.nodeReservations[i]) || (len(actual) != 0 && !reflect.DeepEqual(actual, tc.nodeReservations[i])) {
					t.Errorf("%s reservations = %v, want %v", name, actual, tc.nodeReservations[i])
				}
			}
		})
	}
}

func TestGroupedRendererUnsupportedScriptFailsBeforeExecution(t *testing.T) {
	for _, tail := range []string{
		"scontrol show node | grep node-01\n)\n",
		"hostname && hostname\n)\n",
		"hostname\n",
		")\necho \"$HOME\"\n",
	} {
		t.Run(tail, func(t *testing.T) {
			cluster, handler := rendererScriptCluster(t)
			before := sortedRendererNodes(cluster)
			calls := 0
			renderer := func(rocs.RenderContext) (rocs.CommandResponse, bool, error) {
				calls++
				return rocs.CommandResponse{Stdout: "must not run\n"}, true, nil
			}
			result := handler.HandleCommandWithRendererSelector(simcore.ControlNode,
				"(\nscontrol update state=DRAIN nodename=node-01 reason=unexpected\n"+tail,
				func(string) (rocs.RendererFunc, []string) {
					return renderer, nil
				})
			if result.ExitCode != 2 || !strings.Contains(result.Stderr, "unsupported script") {
				t.Errorf("result = %+v, want unsupported-script failure", result)
			}
			if calls != 0 || !reflect.DeepEqual(before, sortedRendererNodes(cluster)) {
				t.Error("unsupported script invoked its renderer or changed state")
			}
		})
	}
}

func TestGroupedRendererUsesPrimitiveResultsForControlFlow(t *testing.T) {
	cluster, handler := rendererScriptCluster(t)
	var commands, selectedCommands []string
	renderer := func(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
		commands = append(commands, ctx.Event.Command)
		if nodes := ctx.Nodes(); len(nodes) != 1 || nodes[0].ID != "node-02" {
			t.Errorf("primitive %q received snapshot %+v, want forwarded node-02 selection", ctx.Event.Command, nodes)
		}
		if ctx.Event.Command != "probe" {
			return rocs.CommandResponse{}, false, nil
		}
		node, _ := cluster.GetNode("node-01")
		if node.DrainReason != "custom" {
			t.Errorf("probe ran before the preceding update: %+v", node)
		}
		return rocs.CommandResponse{Stdout: "custom output\n", Stderr: "custom error\n", ExitCode: 1}, true, nil
	}
	result := handler.HandleCommandWithRendererSelector(simcore.ControlNode,
		rendererPingGate+"(\nscontrol update state=DRAIN nodename=node-01 reason=custom\n"+
			"probe || { echo 'probe failed'; exit 7; }\n"+
			"scontrol update state=RESUME nodename=node-01\n)\necho \"group exit=$?\"\n",
		func(command string) (rocs.RendererFunc, []string) {
			selectedCommands = append(selectedCommands, command)
			return renderer, []string{"node-02"}
		})
	if result.Stdout != "custom output\nprobe failed\ngroup exit=7\n" || result.Stderr != "custom error\n" || result.ExitCode != 0 {
		t.Fatalf("result = %+v", result)
	}
	if len(commands) != 3 {
		t.Errorf("rendered commands = %v, want ping, drain, probe only", commands)
	}
	if !reflect.DeepEqual(selectedCommands, commands) {
		t.Errorf("selected commands = %v, want only executed primitives %v", selectedCommands, commands)
	}
	node, _ := cluster.GetNode("node-01")
	if !node.SlurmFlags[rocs.SlurmFlagDrain] {
		t.Error("resume ran after the group exited")
	}
}

func TestPrimitiveRendererOverridesDefault(t *testing.T) {
	_, handler := rendererScriptCluster(t)
	want := &simcore.CommandResult{Stdout: "custom output\n", Stderr: "custom error\n", ExitCode: 4}
	renderer := func(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
		if ctx.Event.Command != "hostname" || ctx.Node.ID != "node-01" || ctx.Event.Control {
			t.Errorf("unexpected primitive render context: %+v", ctx)
		}
		return rocs.CommandResponse{Stdout: want.Stdout, Stderr: want.Stderr, ExitCode: want.ExitCode}, true, nil
	}
	result := handler.HandleCommandWithRendererSelector("node-01", "hostname", func(string) (rocs.RendererFunc, []string) {
		return renderer, nil
	})
	if !reflect.DeepEqual(result, want) {
		t.Errorf("result = %+v, want %+v", result, want)
	}
}

func TestGroupedRendererFallbackKeepsCanonicalGoContext(t *testing.T) {
	cluster, handler := rendererScriptCluster(t)
	const original = "scontrol update state='DRAIN' nodename='node-01' reason='moving'"
	const canonical = "scontrol update state=DRAIN nodename=node-01 reason=moving"
	selectorCalls, callbackCalls, defaultCalls := 0, 0, 0
	cluster.RegisterRenderer(rocs.ActionSlurmDrain, func(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
		defaultCalls++
		if ctx.Event.Command != canonical {
			t.Errorf("default renderer command = %q, want canonical %q", ctx.Event.Command, canonical)
		}
		if len(ctx.Nodes()) != 3 {
			t.Error("custom snapshot scope restricted the default renderer's nodes")
		}
		return rocs.CommandResponse{Stdout: "canonical response\n"}, true, nil
	})
	result := handler.HandleCommandWithRendererSelector("node-01", "(\n"+original+"\n)\n", func(command string) (rocs.RendererFunc, []string) {
		selectorCalls++
		if command != original {
			t.Errorf("selector command = %q, want original spelling %q", command, original)
		}
		node, _ := cluster.GetNode("node-01")
		if node.SlurmFlags[rocs.SlurmFlagDrain] {
			t.Error("selector ran after the command's effects")
		}
		return func(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
			callbackCalls++
			if ctx.Event.Command != original || ctx.Event.Kind != rocs.ActionSlurmDrain {
				t.Errorf("callback command/kind = %q/%q, want original spelling and canonical classification", ctx.Event.Command, ctx.Event.Kind)
			}
			if len(ctx.Nodes()) != 0 || !ctx.Node.SlurmFlags[rocs.SlurmFlagDrain] {
				t.Errorf("callback did not receive the requested post-action snapshot: %+v", ctx)
			}
			return rocs.CommandResponse{}, false, nil
		}, []string{}
	})
	if result.Stdout != "canonical response\n" || result.ExitCode != 0 || selectorCalls != 1 || callbackCalls != 1 || defaultCalls != 1 {
		t.Fatalf("result = %+v, selector calls = %d, callback calls = %d, default calls = %d", result, selectorCalls, callbackCalls, defaultCalls)
	}
	node, _ := cluster.GetNode("node-01")
	if !node.SlurmFlags[rocs.SlurmFlagDrain] || node.DrainReason != "moving" {
		t.Errorf("canonical state update did not execute: %+v", node)
	}
}

func TestRendererSelectorScopesPerPrimitive(t *testing.T) {
	_, handler := rendererScriptCluster(t)
	commands := []string{"hostname", "scontrol show nodes", "sinfo"}
	scopes := map[string][]string{
		"hostname":            {},
		"scontrol show nodes": {"node-02"},
		"sinfo":               nil,
	}
	wantNodes := map[string][]string{
		"hostname":            {},
		"scontrol show nodes": {"node-02"},
		"sinfo":               {"keeper", "node-01", "node-02"},
	}
	var selected, rendered []string
	result := handler.HandleCommandWithRendererSelector("node-01", "(\n"+strings.Join(commands, "\n")+"\n)\n", func(command string) (rocs.RendererFunc, []string) {
		selected = append(selected, command)
		scope, ok := scopes[command]
		if !ok {
			t.Fatalf("selected unexpected command %q", command)
		}
		return func(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
			rendered = append(rendered, ctx.Event.Command)
			var ids []string
			for _, node := range ctx.Nodes() {
				ids = append(ids, node.ID)
			}
			slices.Sort(ids)
			if !slices.Equal(ids, wantNodes[command]) || ctx.Node.ID != "node-01" {
				t.Errorf("%q snapshot nodes = %v, command node = %q; want nodes %v and node-01", command, ids, ctx.Node.ID, wantNodes[command])
			}
			return rocs.CommandResponse{Stdout: command + "\n"}, true, nil
		}, scope
	})
	if result.ExitCode != 0 || result.Stdout != strings.Join(commands, "\n")+"\n" {
		t.Fatalf("result = %+v", result)
	}
	if !slices.Equal(selected, commands) || !slices.Equal(rendered, commands) {
		t.Errorf("selected = %v, rendered = %v, want %v", selected, rendered, commands)
	}
}

func TestRendererSelectorRejectsUnknownScopeBeforeEffects(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		t.Run(fmt.Sprintf("grouped=%v", grouped), func(t *testing.T) {
			cluster, handler := rendererScriptCluster(t)
			before := sortedRendererNodes(cluster)
			command := "scontrol update state=DRAIN nodename=node-01 reason=scoped"
			if grouped {
				command = "(\n" + command + "\n)\n"
			}
			selected, rendered := 0, 0
			result := handler.HandleCommandWithRendererSelector("node-01", command, func(string) (rocs.RendererFunc, []string) {
				selected++
				return func(rocs.RenderContext) (rocs.CommandResponse, bool, error) {
					rendered++
					return rocs.CommandResponse{}, true, nil
				}, []string{"missing"}
			})
			if result.ExitCode != 1 || !strings.Contains(result.Stderr, `snapshot node "missing" not found`) {
				t.Errorf("result = %+v, want invalid-snapshot failure", result)
			}
			if selected != 1 || rendered != 0 || !reflect.DeepEqual(before, sortedRendererNodes(cluster)) {
				t.Errorf("invalid scope changed state or rendered: selected = %d, rendered = %d", selected, rendered)
			}
		})
	}
}

func TestRendererSelectorWithoutRendererUsesDefault(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		t.Run(fmt.Sprintf("grouped=%v", grouped), func(t *testing.T) {
			_, handler := rendererScriptCluster(t)
			command := "hostname"
			if grouped {
				command = "(\nhostname\n)\n"
			}
			calls := 0
			result := handler.HandleCommandWithRendererSelector("node-01", command, func(string) (rocs.RendererFunc, []string) {
				calls++
				// No renderer means no snapshot, so irrelevant node IDs are ignored.
				return nil, []string{"missing"}
			})
			if result.ExitCode != 0 || result.Stdout != "node-01\n" || calls != 1 {
				t.Errorf("result = %+v, selector calls = %d", result, calls)
			}
			if want := handler.HandleCommand("node-01", command); !reflect.DeepEqual(result, want) {
				t.Errorf("selector result = %+v, default result = %+v", result, want)
			}
		})
	}
}

func TestRendererFallbackExecutesActionOnce(t *testing.T) {
	for _, grouped := range []bool{false, true} {
		t.Run(fmt.Sprintf("grouped=%v", grouped), func(t *testing.T) {
			cluster := rocs.NewClusterState("node-01")
			rocsrender.RegisterDefaults(cluster)
			if err := cluster.InjectScenario("node-01", &rocs.Scenario{
				ID: "count-actions", InitialState: "before",
				Actions: []rocs.Action{
					{Name: "first", Kind: rocs.ActionObservation, From: []rocs.StateID{"before"}, To: "once", RecordAttempt: "probe"},
					{Name: "second", Kind: rocs.ActionObservation, From: []rocs.StateID{"once"}, To: "twice", RecordAttempt: "probe"},
				},
			}); err != nil {
				t.Fatal(err)
			}
			command := "hostname"
			if grouped {
				command = "(\nhostname\n)\n"
			}
			calls := 0
			renderer := func(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
				calls++
				if ctx.Event.Command != "hostname" || ctx.Node.State != "once" || ctx.Action.To != "once" {
					t.Errorf("callback did not see the primitive's post-action state: %+v", ctx)
				}
				return rocs.CommandResponse{}, false, nil
			}
			result := simcore.NewClusterCommandHandler(cluster).HandleCommandWithRendererSelector("node-01", command,
				func(string) (rocs.RendererFunc, []string) {
					return renderer, nil
				})
			if result.ExitCode != 0 || result.Stdout != "node-01\n" || calls != 1 {
				t.Fatalf("result = %+v, calls = %d", result, calls)
			}
			node, _ := cluster.GetNode("node-01")
			if node.State != "once" || node.Attempts["probe"] != 1 {
				t.Errorf("action executed more than once: state=%s, attempts=%v", node.State, node.Attempts)
			}
		})
	}
}

func TestControlNodeTargetsPreserveDeployedRegistryID(t *testing.T) {
	for _, target := range []string{simcore.ControlNode, "mcs-scontrol", "unregistered-control"} {
		t.Run(target, func(t *testing.T) {
			cluster := rocs.NewClusterState("node-02", "node-01")
			rocsrender.RegisterDefaults(cluster)
			if err := cluster.InjectScenario("node-01", &rocs.Scenario{
				ID: "worker-observation", InitialState: "waiting",
				Commands: map[string]rocs.CommandMode{
					"rocs-list-nodes":    rocs.CommandModeSilentSuccess,
					"scontrol show node": rocs.CommandModeSilentSuccess,
				},
				Actions: []rocs.Action{
					{Name: "inventory", Kind: rocs.ActionObservation, From: []rocs.StateID{"waiting"}, To: "observed"},
					{Name: "slurm", Kind: rocs.ActionScontrolShow, From: []rocs.StateID{"waiting"}, To: "observed"},
				},
			}); err != nil {
				t.Fatal(err)
			}
			handler := simcore.NewClusterCommandHandler(cluster)
			for _, command := range []string{"rocs-list-nodes", "scontrol show node --json"} {
				result := handler.HandleCommand(target, command)
				if target == "unregistered-control" {
					if result.ExitCode == 0 || !strings.Contains(result.Stderr, `node "unregistered-control" not found`) {
						t.Fatalf("unknown control target = %+v, want an unknown-node error", result)
					}
					continue
				}
				if result.ExitCode != 0 || !strings.Contains(result.Stdout, `"node-01"`) || !strings.Contains(result.Stdout, `"node-02"`) {
					t.Fatalf("%s = %+v, want the cluster inventory", command, result)
				}
			}
			first, _ := cluster.GetNode("node-01")
			if first.State != "waiting" || len(first.Attempts) != 0 || len(cluster.ListNodes()) != 2 {
				t.Fatalf("control commands changed worker state or inventory: %+v", first)
			}
			if target == "unregistered-control" {
				return
			}
			if _, err := cluster.ApplySSHCommand("node-01", "ipmitool -H node-01.bmc chassis power off"); err != nil {
				t.Fatal(err)
			}
			if result := handler.HandleCommand(target, "scontrol ping"); result.ExitCode != 0 || !strings.Contains(result.Stdout, "is UP") {
				t.Fatalf("control ping with a powered-off first worker = %+v", result)
			}
			if result := handler.HandleCommand(target, "scontrol update state=DRAIN nodename=node-02 reason=maintenance"); result.ExitCode != 0 {
				t.Fatalf("targeted control update = %+v", result)
			}
			second, _ := cluster.GetNode("node-02")
			if !second.SlurmFlags[rocs.SlurmFlagDrain] || second.DrainReason != "maintenance" {
				t.Fatalf("control update did not reach its named worker: %+v", second)
			}
		})
	}
}

// The successful probe uses only its command node. The skipped report route
// needs the whole cluster; including that scope wastes copying on every probe.
// Both paths use Go callbacks so the comparison excludes Starlark conversion.
func BenchmarkRendererSelectorMixedScript(b *testing.B) {
	const script = "(\nprobe || { cluster-report; exit 1; }\n)\n"
	for _, nodeCount := range []int{10, 1000} {
		b.Run(fmt.Sprintf("nodes=%d", nodeCount), func(b *testing.B) {
			ids := make([]string, nodeCount)
			for i := range ids {
				ids[i] = fmt.Sprintf("node-%04d", i)
			}
			for _, perPrimitive := range []bool{false, true} {
				name := "whole_script_union"
				if perPrimitive {
					name = "per_primitive"
				}
				b.Run(name, func(b *testing.B) {
					handler := simcore.NewClusterCommandHandler(rocs.NewClusterState(ids...))
					renderer := func(ctx rocs.RenderContext) (rocs.CommandResponse, bool, error) {
						return rocs.CommandResponse{Stdout: ctx.Node.ID}, true, nil
					}
					selector := func(command string) (rocs.RendererFunc, []string) {
						if perPrimitive && command == "probe" {
							return renderer, []string{}
						}
						return renderer, nil
					}
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						result := handler.HandleCommandWithRendererSelector(ids[0], script, selector)
						if result.ExitCode != 0 || result.Stdout != ids[0] {
							b.Fatalf("result = %+v, want the successful probe only", result)
						}
					}
				})
			}
		})
	}
}
