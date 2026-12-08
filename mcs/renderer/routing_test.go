// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package renderer

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

func TestRenderRouteSnapshotNodeRegistration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		nodes  starlark.Value
		mutate bool
		want   []string
	}{
		{name: "omitted"},
		{name: "none", nodes: starlark.None},
		{name: "serials-and-duplicates", nodes: starlark.NewList([]starlark.Value{
			starlark.String("serial-02"), starlark.String("node-01"), starlark.String("node-02"),
		}), want: []string{"node-02", "node-01"}},
		{name: "empty", nodes: starlark.NewList(nil), want: []string{}},
		{name: "detached-list", nodes: starlark.NewList([]starlark.Value{starlark.String("node-02")}), mutate: true, want: []string{"node-02"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := NewTable(mcs.NewClusterState("node-01", "node-02"))
			if err := harness.cluster.SetNodeSerial("node-02", "serial-02"); err != nil {
				t.Fatal(err)
			}
			handler := starlark.NewBuiltin("unused", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
				return starlark.None, nil
			})
			var kwargs []starlark.Tuple
			if tc.nodes != nil {
				kwargs = []starlark.Tuple{{starlark.String("nodes"), tc.nodes}}
			}
			if _, err := harness.OnRender(nil, nil, starlark.Tuple{starlark.String("node-01"), starlark.String("probe"), handler}, kwargs); err != nil {
				t.Fatal(err)
			}
			if tc.mutate {
				if err := tc.nodes.(*starlark.List).SetIndex(0, starlark.String("keeper")); err != nil {
					t.Fatal(err)
				}
			}
			if got := harness.routes["node-01"]["probe"].snapshotNodeIDs; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("registered snapshot IDs = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestRenderRouteSnapshotNodesRejectsInvalidRegistration(t *testing.T) {
	for _, tc := range []struct {
		name  string
		nodes starlark.Value
		want  string
	}{
		{name: "string", nodes: starlark.String("node-01"), want: "nodes must be a list or None"},
		{name: "tuple", nodes: starlark.Tuple{starlark.String("node-01")}, want: "nodes must be a list or None"},
		{name: "element", nodes: starlark.NewList([]starlark.Value{starlark.MakeInt(1)}), want: "nodes[0] must be a string"},
		{name: "unknown", nodes: starlark.NewList([]starlark.Value{starlark.String("missing")}), want: `MCS node "missing" not found`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := NewTable(mcs.NewClusterState("node-01"))
			handler := starlark.NewBuiltin("unused", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
				return starlark.None, nil
			})
			_, err := harness.OnRender(nil, nil, starlark.Tuple{starlark.String("node-01"), starlark.String("probe"), handler, tc.nodes}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("registration error = %v, want %q", err, tc.want)
			}
			if len(harness.routes) != 0 {
				t.Fatal("invalid registration installed a route")
			}
		})
	}
}

func TestRenderScopeMatchesPrimitive(t *testing.T) {
	routes := []invocationRoute{
		{substring: "fleet-report", route: &route{}},
		{substring: "probe", route: &route{snapshotNodeIDs: []string{}}},
		{substring: "rack", route: &route{snapshotNodeIDs: []string{"node-3", "node-2"}}},
		{substring: "pair", route: &route{snapshotNodeIDs: []string{"node-1", "node-2"}}},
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
			renderer, scope := (&Invocation{routes: routes}).selectRenderer(t.Context(), "node-1", tc.command, nil, nil)
			if (renderer != nil) != tc.matched || !reflect.DeepEqual(scope, tc.want) {
				t.Fatalf("renderer present = %v, snapshot scope = %#v; want %v, %#v", renderer != nil, scope, tc.matched, tc.want)
			}
		})
	}
}

func TestRenderRouteCancellationUnblocksSuccessors(t *testing.T) {
	for _, blocked := range []int{0, 1, -1} {
		t.Run(starlark.MakeInt(blocked).String(), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			invocation := &Invocation{done: make(chan struct{})}
			for i := range 2 {
				predecessor := make(chan struct{})
				if i != blocked {
					close(predecessor)
				}
				invocation.routes = append(invocation.routes, invocationRoute{after: predecessor})
			}
			// Even ready queues must not allow an already canceled command to
			// apply effects. A nil handler makes accidental execution fail here.
			if blocked == -1 {
				cancel()
			}
			result := make(chan *simcore.CommandResult, 1)
			started := make(chan struct{})
			go func() {
				close(started)
				result <- invocation.Handle(ctx, nil, "node-1", "probe", nil, nil)
			}()
			<-started
			cancel()
			if got := <-result; got.ExitCode != 1 || !strings.Contains(got.Stderr, context.Canceled.Error()) {
				t.Fatalf("canceled render result = %#v, want canceled failure", got)
			}
			select {
			case <-invocation.done:
			default:
				t.Fatal("canceled render did not release its successors")
			}
		})
	}
}

func configuredTable(t *testing.T, source string, nodes ...string) *Table {
	t.Helper()
	thread := &starlark.Thread{Name: t.Name()}
	globals, err := starlark.ExecFileOptions(&syntax.FileOptions{}, thread, "renderer.star", source, nil)
	if err != nil {
		t.Fatal(err)
	}
	table := NewTable(mcs.NewClusterState(nodes...))
	cluster := &starlarkstruct.Module{Name: "mcs", Members: starlark.StringDict{
		"on_render": starlark.NewBuiltin("mcs.on_render", table.OnRender),
	}}
	if _, err := starlark.Call(thread, globals["configure"], starlark.Tuple{cluster, starlark.NewDict(0)}, nil); err != nil {
		t.Fatal(err)
	}
	return table
}

func TestRendererSelectionPreservesFIFOAndLongestSubstring(t *testing.T) {
	table := configuredTable(t, `
def configure(cluster, config):
    cluster.on_render("node-1", "probe", lambda call: {"stdout": "short"})
    cluster.on_render("node-1", "specific-probe", lambda call: {"stdout": str(call.sequence)})
`, "node-1")
	first := table.Reserve("node-1", "specific-probe", "")
	if first == nil || len(first.routes) != 2 || first.routes[0].substring != "specific-probe" || first.routes[1].substring != "probe" {
		t.Fatalf("first invocation = %+v", first)
	}
	for _, candidate := range first.routes {
		if candidate.sequence != 1 {
			t.Fatalf("first candidate sequence = %d", candidate.sequence)
		}
		select {
		case <-candidate.after:
		default:
			t.Fatal("first route was not ready")
		}
	}
	second := table.Reserve("node-1", "probe", "")
	if second == nil || len(second.routes) != 1 || second.routes[0].sequence != 2 || second.routes[0].after != first.done {
		t.Fatal("second invocation did not depend on the first")
	}
	select {
	case <-second.routes[0].after:
		t.Fatal("second route ran ahead of predecessor")
	default:
	}
	close(first.done)
	<-second.routes[0].after
	close(second.done)
}

func TestRendererSnapshotScopeExcludesUnrelatedPrimitives(t *testing.T) {
	table := configuredTable(t, `
def configure(cluster, config):
    cluster.on_render("node-1", "probe-local", lambda call: None, nodes=[])
    cluster.on_render("node-1", "probe-peers", lambda call: None, nodes=["node-2"])
    cluster.on_render("node-1", "peers", lambda call: None, nodes=["node-1", "node-2"])
    cluster.on_render("node-1", "report", lambda call: None)
`, "node-1", "node-2")
	selected := table.Reserve("node-1", "(\nprobe-local\nprobe-peers\nreport\n)", "")
	defer close(selected.done)
	for _, test := range []struct {
		command string
		nodes   string
		all     bool
		render  bool
	}{
		{command: "probe-local", render: true},
		{command: "probe-peers", nodes: "node-1,node-2", render: true},
		{command: "report", all: true, render: true},
		{command: "scontrol ping", all: true},
	} {
		t.Run(test.command, func(t *testing.T) {
			renderer, nodes := selected.selectRenderer(t.Context(), "node-1", test.command, nil, nil)
			if (renderer != nil) != test.render || (nodes == nil) != test.all || strings.Join(nodes, ",") != test.nodes {
				t.Fatalf("scope = %v (nil=%v), renderer=%v", nodes, nodes == nil, renderer != nil)
			}
		})
	}
}

func TestStaticOverrideDoesNotReserveRendererQueue(t *testing.T) {
	table := configuredTable(t, `
def configure(cluster, config):
    cluster.on_render("node-1", "probe", lambda call: None)
`, "node-1")
	if selected := table.Reserve("node-1", "probe", "probe"); selected != nil {
		t.Fatal("a tied static override did not win")
	}
	selected := table.Reserve("node-1", "probe", "")
	defer close(selected.done)
	if selected.routes[0].sequence != 1 {
		t.Fatal("static override consumed a renderer sequence")
	}
	select {
	case <-selected.routes[0].after:
	default:
		t.Fatal("static override left a pending queue reservation")
	}
}
