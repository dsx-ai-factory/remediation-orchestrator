// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripttest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/starlarkrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

func rendererHosts(t *testing.T, ctx context.Context, cluster *mcs.ClusterState, source string, config *starlark.Dict) (*starlarkrt.Runtime, *mcsCluster) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "renderer.star", source)
	if config == nil {
		config = starlark.NewDict(0)
	}
	native := starlarkrt.New(ctx, cluster, starlarkrt.Options{})
	if err = native.Load(root, "renderer.star", config); err != nil {
		t.Fatal(err)
	}
	thread := &starlark.Thread{Name: "route parity"}
	globals, err := starlark.ExecFileOptions(&syntax.FileOptions{Set: true, Recursion: true}, thread, filepath.Join(root, "renderer.star"), source, scriptrt.CoreStarlarkBuiltins())
	if err != nil {
		t.Fatal(err)
	}
	globals.Freeze()
	harness := newRenderHarness(t, cluster)
	harness.test.ctx = ctx
	if _, err := starlark.Call(thread, globals["configure"], starlark.Tuple{harness, config}, nil); err != nil {
		t.Fatal(err)
	}
	return native, harness
}

func TestScriptAndStandaloneRendererRoutesAgree(t *testing.T) {
	const source = `
def render(call):
    if call.command == "probe invalid":
        return []
    if call.command == "probe field":
        return {"disconnect": False}
    if call.command == "probe error":
        fail("renderer failed")
    if call.command == "probe status":
        return {"stdout": "partial", "stderr": "failed command", "exit_code": 7}
    return {"stdout": json.encode({"target": call.target, "node": call.node.id, "scope": sorted(call.nodes.keys()), "env": call.env})}
def decline(call):
    return None
def configure(cluster, config):
    for target in config["nodes"] + ["mcs-scontrol"]:
        cluster.on_render(target, "probe", render, nodes=[] if target == "mcs-scontrol" else ["node-2"])
        cluster.on_render(target, "long-probe", decline, nodes=["node-1"])
    cluster.on_render("unknown", "alias-probe", render, nodes=[])
`
	for _, literalDefault := range []bool{false, true} {
		t.Run(map[bool]string{false: "bridge-alias", true: "literal-default-node"}[literalDefault], func(t *testing.T) {
			cluster := mcs.NewClusterState("aaa", "node-1", "node-2")
			nodes := []starlark.Value{starlark.String("aaa"), starlark.String("node-1"), starlark.String("node-2")}
			if literalDefault {
				cluster.AddNode("default")
				nodes = append(nodes, starlark.String("default"))
			}
			if err := cluster.SetNodeSerial("node-1", "serial-1"); err != nil {
				t.Fatal(err)
			}
			config := renderTestResponse(t, starlark.StringDict{"nodes": starlark.NewList(nodes)})
			native, harness := rendererHosts(t, t.Context(), cluster, source, config)
			for _, target := range []string{"", "default", "unknown", "mcs-scontrol", "node-1", "serial-1"} {
				for _, tc := range []struct {
					command string
					exit    int
					message string
				}{
					{command: "probe"},
					{command: "long-probe"},
					{command: "alias-probe"},
					{command: "probe invalid", exit: 1, message: "mcs.on_render: handler must return a dict or None, got list"},
					{command: "probe field", exit: 1, message: "mcs.on_render: unknown response field"},
					{command: "probe error", exit: 1, message: "renderer failed"},
					{command: "probe status", exit: 7, message: "failed command"},
				} {
					environment := map[string]string{"CONFIG": "request"}
					want := native.HandleCommandWithEnvironment(target, tc.command, environment)
					got := harness.HandleCommandWithEnvironment(target, tc.command, environment)
					if want.ExitCode != tc.exit || !reflect.DeepEqual(got, want) || !strings.Contains(got.Stderr, tc.message) {
						t.Fatalf("%q %q: script=%+v, standalone=%+v; want exit %d and %q", target, tc.command, got, want, tc.exit, tc.message)
					}
					if tc.command == "probe" {
						var call struct {
							Target string
							Node   string
							Scope  []string
						}
						if err := json.Unmarshal([]byte(got.Stdout), &call); err != nil {
							t.Fatal(err)
						}
						wantNode, wantScope := "aaa", []string{}
						switch target {
						case "default":
							if literalDefault {
								wantNode, wantScope = "default", []string{"node-2"}
							}
						case "node-1", "serial-1":
							wantNode, wantScope = "node-1", []string{"node-2"}
						}
						if call.Target != target || call.Node != wantNode || !reflect.DeepEqual(call.Scope, wantScope) {
							t.Errorf("%q: rendered target=%q, node=%q, scope=%v; want target=%q, node=%q, scope=%v", target, call.Target, call.Node, call.Scope, target, wantNode, wantScope)
						}
					}
				}
			}
		})
	}
}

func TestScriptAndStandaloneRendererCancellationAgree(t *testing.T) {
	entered := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return
		}
		entered <- struct{}{}
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	host := starlarkrt.HostModule(ctx)["host"].(starlark.HasAttrs)
	postForm, err := host.Attr("post_form")
	if err != nil {
		t.Fatal(err)
	}
	config := renderTestResponse(t, starlark.StringDict{"url": starlark.String(server.URL), "post_form": postForm})
	native, harness := rendererHosts(t, ctx, mcs.NewClusterState("node-1"), `
def configure(cluster, config):
    def render(call):
        config["post_form"](config["url"], {}, file_field="file", file_name="result.json", body="{}")
        return {}
    cluster.on_render("node-1", "probe", render)
`, config)
	nativeResult, scriptResult := make(chan *simcore.CommandResult, 1), make(chan *simcore.CommandResult, 1)
	go func() { nativeResult <- native.HandleCommand("node-1", "probe") }()
	go func() { scriptResult <- harness.HandleCommand("node-1", "probe") }()
	for range 2 {
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("renderer did not enter the blocking host call")
		}
	}
	cancel()
	var nativeResponse, scriptResponse *simcore.CommandResult
	select {
	case nativeResponse = <-nativeResult:
	case <-time.After(5 * time.Second):
		t.Fatal("standalone renderer ignored cancellation")
	}
	select {
	case scriptResponse = <-scriptResult:
	case <-time.After(5 * time.Second):
		t.Fatal("script renderer ignored cancellation")
	}
	if !reflect.DeepEqual(nativeResponse, scriptResponse) || nativeResponse.ExitCode != 1 || nativeResponse.Stderr != "mcs.on_render: context canceled\n" {
		t.Fatalf("canceled responses differ: standalone=%+v, script=%+v", nativeResponse, scriptResponse)
	}
	if len(harness.test.assertions) != 1 {
		t.Fatalf("callback failure produced %d test assertions, want 1", len(harness.test.assertions))
	}
}
