// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripttest

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/rocs"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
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
			harness := newRenderHarness(t, rocs.NewClusterState("node-01", "node-02"))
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
			if _, err := harness.onRender(nil, nil, starlark.Tuple{starlark.String("node-01"), starlark.String("probe"), handler}, kwargs); err != nil {
				t.Fatal(err)
			}
			if tc.mutate {
				if err := tc.nodes.(*starlark.List).SetIndex(0, starlark.String("keeper")); err != nil {
					t.Fatal(err)
				}
			}
			if got := harness.renderers["node-01"]["probe"].snapshotNodeIDs; !reflect.DeepEqual(got, tc.want) {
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
		{name: "unknown", nodes: starlark.NewList([]starlark.Value{starlark.String("missing")}), want: `ROCS node "missing" not found`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newRenderHarness(t, rocs.NewClusterState("node-01"))
			handler := starlark.NewBuiltin("unused", func(_ *starlark.Thread, _ *starlark.Builtin, _ starlark.Tuple, _ []starlark.Tuple) (starlark.Value, error) {
				return starlark.None, nil
			})
			_, err := harness.onRender(nil, nil, starlark.Tuple{starlark.String("node-01"), starlark.String("probe"), handler, tc.nodes}, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("registration error = %v, want %q", err, tc.want)
			}
			if len(harness.renderers) != 0 {
				t.Fatal("invalid registration installed a route")
			}
		})
	}
}
