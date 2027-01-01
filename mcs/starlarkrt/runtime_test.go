// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package starlarkrt

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func rendererFile(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRendererPostActionAndNoneKeepCoreExecution(t *testing.T) {
	cluster := mcs.NewClusterState("node-1")
	mcsrender.RegisterDefaults(cluster)
	scenario, err := mcs.ParseScenarioConfig([]byte(`
id = "repair"
initial_state = "faulted"
[node_state]
failing_checks = ["check.clear"]
[commands]
"repair-probe" = "silent_success"
[[action]]
name = "repair"
kind = "observation.command"
from = ["faulted"]
to = "recovered"
commands_any = ["repair-probe"]
clear_checks = ["check.clear"]
record_attempt = "repair"
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    def render(call):
        if call.command == "repair-probe":
            return None
        return {"stdout": "%s|%s|%s|%s" % (call.sequence, call.node.state, call.nodes["node-1"].attempts["repair"], len(call.node.failing_checks))}
    cluster.on_render("node-1", "repair-probe", render)
`)
	runtime := New(context.Background(), cluster, Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	first := runtime.HandleCommand("node-1", "repair-probe")
	if first.ExitCode != 0 || first.Stdout != "" {
		t.Fatalf("None response = %+v", first)
	}
	second := runtime.HandleCommand("node-1", "repair-probe inspect")
	if second.ExitCode != 0 || second.Stdout != "2|recovered|1|0" {
		t.Fatalf("post-action response = %+v", second)
	}
}

func TestGroupedCommandsPreserveLiteralTextAndPrimitiveFallback(t *testing.T) {
	cluster := mcs.NewClusterState("node-1")
	mcsrender.RegisterDefaults(cluster)
	if err := cluster.InjectScenario("node-1", &mcs.Scenario{ID: "single", InitialState: "ready", TotalChecks: 10}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    def render(call):
        if call.nodes or call.node.id != "node-1":
            fail("expected only the command node outside call.nodes")
        if call.node.scenario.id != "single" or call.node.scenario.total_checks != 10:
            fail("incorrect command-node scenario metadata")
        return {"stdout": call.command + "\n"} if "probe" in call.command else None
    cluster.on_render("mcs-scontrol", "probe", render, nodes=[])
`)
	runtime := New(context.Background(), cluster, Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	result := runtime.HandleCommand("unknown", "(\nprobe 'literal value'\nscontrol ping\n)\n")
	if result.ExitCode != 0 || !strings.Contains(result.Stdout, "probe 'literal value'\n") || !strings.Contains(result.Stdout, "UP") {
		t.Fatalf("grouped response = %+v", result)
	}
}

func TestRendererSnapshotNodeSelection(t *testing.T) {
	for _, test := range []struct {
		name, selection, want string
	}{
		{"omitted", "", "node-1|node-1,node-2,node-3"},
		{"none", ", nodes=None", "node-1|node-1,node-2,node-3"},
		{"serial_and_duplicate", `, nodes=["serial-2", "node-2"]`, "node-1|node-2"},
		{"empty", ", nodes=[]", "node-1|"},
		{"copied_list", ", nodes=scope", "node-1|node-2"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cluster := mcs.NewClusterState("node-1", "node-2", "node-3")
			if err := cluster.SetNodeSerial("node-2", "serial-2"); err != nil {
				t.Fatal(err)
			}
			if err := cluster.InjectScenario("node-1", &mcs.Scenario{ID: "first", InitialState: "ready", TotalChecks: 10}); err != nil {
				t.Fatal(err)
			}
			if err := cluster.InjectScenario("node-2", &mcs.Scenario{ID: "second", InitialState: "ready", TotalChecks: 20}); err != nil {
				t.Fatal(err)
			}
			root := t.TempDir()
			rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    scope = ["node-2"]
    def render(call):
        if call.node.scenario.id != "first" or call.node.scenario.total_checks != 10:
            fail("incorrect command-node scenario metadata")
        expected = {"node-1": ("first", 10), "node-2": ("second", 20), "node-3": ("", 0)}
        for node in call.nodes.values():
            if (node.scenario.id, node.scenario.total_checks) != expected[node.id]:
                fail("incorrect selected-node scenario metadata: " + node.id)
        return {"stdout": call.node.id + "|" + ",".join(sorted(call.nodes.keys()))}
    for target in ["node-1", "mcs-scontrol"]:
        cluster.on_render(target, "probe", render`+test.selection+`)
    scope.append("node-3")
`)
			runtime := New(context.Background(), cluster, Options{})
			if err := runtime.Load(root, "renderer.star", nil); err != nil {
				t.Fatal(err)
			}
			for _, target := range []string{"node-1", simcore.ControlNode} {
				result := runtime.HandleCommand(target, "probe")
				if result.ExitCode != 0 || result.Stdout != test.want {
					t.Fatalf("%s scoped response = %+v, want %q", target, result, test.want)
				}
			}
		})
	}
}

func TestRendererRejectsInvalidSnapshotNodeSelection(t *testing.T) {
	for _, test := range []struct{ selection, want string }{
		{`"node-1"`, "nodes must be a list or None"},
		{`("node-1",)`, "nodes must be a list or None"},
		{`[1]`, "nodes[0] must be a string"},
		{`["node-1", "missing"]`, `nodes[1]: MCS node "missing" not found`},
		{`["unknown"]`, `MCS node "unknown" not found`},
		{`["mcs-scontrol"]`, `MCS node "mcs-scontrol" not found`},
	} {
		t.Run(test.selection, func(t *testing.T) {
			root := t.TempDir()
			rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    cluster.on_render("node-1", "probe", lambda call: {}, nodes=`+test.selection+`)
`)
			runtime := New(context.Background(), mcs.NewClusterState("node-1"), Options{})
			if err := runtime.Load(root, "renderer.star", nil); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Load error = %v, want %q", err, test.want)
			}
			if runtime.routes.HasRoutes() {
				t.Fatal("invalid snapshot selection installed a route")
			}
		})
	}
}

func TestScopedRendererFallbackKeepsLiveInventoryAndSingleAction(t *testing.T) {
	cluster := mcs.NewClusterState("node-1", "node-2")
	if err := cluster.InjectScenario("node-1", &mcs.Scenario{
		ID: "scoped-fallback", InitialState: "before",
		Actions: []mcs.Action{
			{Name: "first", Kind: mcs.ActionObservation, From: []mcs.StateID{"before"}, To: "once", RecordAttempt: "probe"},
			{Name: "second", Kind: mcs.ActionObservation, From: []mcs.StateID{"once"}, To: "twice", RecordAttempt: "probe"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	fallbackCalls := 0
	cluster.RegisterRenderer(mcs.ActionObservation, func(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		fallbackCalls++
		if ctx.Node.State != "once" || ctx.Node.Attempts["probe"] != 1 || len(ctx.Nodes()) != 3 {
			t.Errorf("fallback lost post-action node or live inventory: node=%+v nodes=%+v", ctx.Node, ctx.Nodes())
		}
		return mcs.CommandResponse{Stdout: "fallback"}, true, nil
	})
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    def render(call):
        if sorted(call.nodes.keys()) != ["node-2"] or call.node.state != "once":
            fail("incorrect post-action scope")
        print("add-node")
        if sorted(call.nodes.keys()) != ["node-2"]:
            fail("scope changed during callback")
        return None
    cluster.on_render("node-1", "probe", render, nodes=["node-2"])
`)
	runtime := New(context.Background(), cluster, Options{Print: func(string) { cluster.AddNode("node-3") }})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	result := runtime.HandleCommand("node-1", "probe")
	if result.ExitCode != 0 || result.Stdout != "fallback" || fallbackCalls != 1 {
		t.Fatalf("fallback result = %+v, calls = %d", result, fallbackCalls)
	}
	node, _ := cluster.GetNode("node-1")
	if node.State != "once" || node.Attempts["probe"] != 1 {
		t.Fatalf("fallback repeated the command action: %+v", node)
	}
}

func TestCallbackSnapshotMutationDoesNotChangeCluster(t *testing.T) {
	cluster := mcs.NewClusterState("node-1", "node-2")
	scenario, err := mcs.ParseScenarioConfig([]byte(`
id = "snapshot"
initial_state = "faulted"
[node_state]
failing_checks = ["check.keep"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := cluster.InjectScenario("node-2", scenario); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    saved = {}
    def render(call):
        if call.sequence == 1:
            saved["first"] = call.nodes["node-2"]
            call.nodes["node-2"].failing_checks.append("callback.only")
        return {"stdout": "%s|%s" % (len(call.nodes["node-2"].failing_checks), len(saved["first"].failing_checks))}
    cluster.on_render("node-1", "probe", render)
`)
	runtime := New(context.Background(), cluster, Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	first := runtime.HandleCommand("node-1", "probe")
	second := runtime.HandleCommand("node-1", "probe")
	if first.ExitCode != 0 || first.Stdout != "2|2" || second.ExitCode != 0 || second.Stdout != "1|2" {
		t.Fatalf("snapshots = %+v, %+v", first, second)
	}
	node, _ := cluster.GetNode("node-2")
	if len(node.FailingChecks) != 1 || !node.IsCheckFailing("check.keep") {
		t.Fatalf("callback mutated cluster: %+v", node)
	}
}

func TestRendererLoadRejectsEscapesCyclesAndInvalidConfigure(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	rendererFile(t, outside, "outside.star", "value = 1\n")
	if err := os.Symlink(filepath.Join(outside, "outside.star"), filepath.Join(root, "linked.star")); err != nil {
		t.Fatal(err)
	}
	rendererFile(t, root, "cycle.star", "load(\"cycle.star\", \"other\")\nvalue = 1\n")
	rendererFile(t, root, "import.star", "load(\"linked.star\", \"value\")\n")
	rendererFile(t, root, "missing.star", "value = 1\n")
	rendererFile(t, root, "failed.star", `
def configure(cluster, config):
    cluster.on_render("node-1", "probe", lambda call: {"stdout": "partial"})
    fail("configuration failed")
`)
	relativeOutside, err := filepath.Rel(root, filepath.Join(outside, "outside.star"))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ script, want string }{
		{"linked.star", "escapes root"},
		{relativeOutside, "escapes root"},
		{filepath.Join(outside, "outside.star"), "root-relative"},
		{"import.star", "escapes root"},
		{"cycle.star", "cyclic renderer load"},
		{"missing.star", "must export configure"},
		{"failed.star", "configuration failed"},
	} {
		t.Run(test.script, func(t *testing.T) {
			runtime := New(context.Background(), mcs.NewClusterState("node-1"), Options{})
			if err := runtime.Load(root, test.script, nil); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Load error = %v, want %q", err, test.want)
			}
			if runtime.routes.HasRoutes() {
				t.Fatal("failed load left active routes")
			}
		})
	}
}

func TestRendererLoadRejectsNonRegularFiles(t *testing.T) {
	for _, kind := range []string{"directory", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "nonregular.star")
			if kind == "directory" {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			} else if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Fatal(err)
			}
			// Check resolution before Load so a regression cannot block reading a FIFO.
			if _, err := resolveFile(root, "nonregular.star"); err == nil || !strings.Contains(err.Error(), "not a regular file") {
				t.Fatalf("resolveFile error = %v, want non-regular file rejection", err)
			}
			rendererFile(t, root, "import.star", "load(\"nonregular.star\", \"value\")\n")
			for _, script := range []string{"nonregular.star", "import.star"} {
				t.Run(script, func(t *testing.T) {
					runtime := New(t.Context(), mcs.NewClusterState("node-1"), Options{})
					if err := runtime.Load(root, script, nil); err == nil || !strings.Contains(err.Error(), "not a regular file") {
						t.Fatalf("Load error = %v, want non-regular file rejection", err)
					}
				})
			}
		})
	}
}

func TestRendererLoadAllowsInternalRegularSymlinks(t *testing.T) {
	root := t.TempDir()
	rendererFile(t, root, "scripts/value.star", "value = \"internal symlinks\"\n")
	rendererFile(t, root, "scripts/renderer.star", `
load("value.star", "value")

def configure(cluster, config):
    cluster.on_render("node-1", "probe", lambda call: {"stdout": value})
`)
	for _, name := range []string{"renderer.star", "value.star"} {
		if err := os.Symlink(filepath.Join("scripts", name), filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	runtime := New(t.Context(), mcs.NewClusterState("node-1"), Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	result := runtime.HandleCommand("node-1", "probe")
	if result.ExitCode != 0 || result.Stdout != "internal symlinks" {
		t.Fatalf("symlink renderer response = %+v", result)
	}
}

func TestGroupedRoutesUseIndependentHandlersAndIsolatedScopes(t *testing.T) {
	cluster := mcs.NewClusterState("node-1", "node-2")
	mcsrender.RegisterDefaults(cluster)
	scenario, err := mcs.ParseScenarioConfig([]byte(`
id = "chain"
initial_state = "ready"
total_checks = 7
[[action]]
name = "probe"
kind = "observation.command"
from = ["ready"]
to = "ready"
commands_any = ["probe"]
record_attempt = "probe"
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatal(err)
	}
	if err := cluster.InjectScenario("node-2", &mcs.Scenario{ID: "peer", InitialState: "ready", TotalChecks: 20}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    def first(call):
        if sorted(call.nodes.keys()) != ["node-2"] or call.nodes["node-2"].scenario.total_checks != 20:
            fail("incorrect peer scope or check total")
        if call.node.scenario.total_checks != 7 or call.node.attempts["probe"] != 1:
            fail("incorrect command state")
        call.node.attempts["probe"] = 99
        return None
    def second(call):
        if call.nodes or call.node.attempts["probe"] != 2:
            fail("incorrect empty scope or repeated effects")
        return {"stdout": "second\n"}
    def common(call):
        if sorted(call.nodes.keys()) != ["node-1"] or call.node.attempts["probe"] != 1:
            fail("callback mutation leaked or incorrect common scope")
        return {"stdout": "first\n"}
    cluster.on_render("node-1", "probe", common, nodes=["node-1"])
    cluster.on_render("node-1", "probe-first", first, nodes=["node-2"])
    cluster.on_render("node-1", "probe-second", second, nodes=[])
`)
	runtime := New(t.Context(), cluster, Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	result := runtime.HandleCommand("node-1", "(\nprobe-first\nprobe-second\nscontrol ping\n)\n")
	if result.ExitCode != 0 || !strings.HasPrefix(result.Stdout, "first\nsecond\n") || !strings.Contains(result.Stdout, "UP") {
		t.Fatalf("grouped chain = %+v", result)
	}
	node, _ := cluster.GetNode("node-1")
	if node.Attempts["probe"] != 2 {
		t.Fatalf("probe effects = %d, want one per primitive", node.Attempts["probe"])
	}
}

func TestDeclinedRouteChainUsesGoFallbackAndStopsOnError(t *testing.T) {
	cluster := mcs.NewClusterState("node-1")
	goCalls := 0
	cluster.RegisterRenderer(mcs.ActionObservation, func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		goCalls++
		return mcs.CommandResponse{Stdout: "Go"}, true, nil
	})
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    def decline(call):
        if call.command == "probe invalid":
            return []
        if call.command == "probe broken":
            fail("renderer failed")
        return None
    cluster.on_render("node-1", "probe", lambda call: None)
    cluster.on_render("node-1", "probe normal", decline)
    cluster.on_render("node-1", "probe invalid", decline)
    cluster.on_render("node-1", "probe broken", decline)
`)
	runtime := New(t.Context(), cluster, Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	if got := runtime.HandleCommand("node-1", "probe normal"); got.ExitCode != 0 || got.Stdout != "Go" || goCalls != 1 {
		t.Fatalf("declined chain = %+v, Go calls = %d", got, goCalls)
	}
	for command, message := range map[string]string{"probe invalid": "dict or None", "probe broken": "renderer failed"} {
		if got := runtime.HandleCommand("node-1", command); got.ExitCode == 0 || !strings.Contains(got.Stderr, message) || goCalls != 1 {
			t.Fatalf("error chain = %+v, Go calls = %d", got, goCalls)
		}
	}
}

func TestRendererErrorVisibleAndMutableClosureSerialized(t *testing.T) {
	cluster := mcs.NewClusterState("node-1")
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    saved = {}
    def render(call):
        if "broken" in call.command:
            fail("renderer failed")
        saved["count"] = saved.get("count", 0) + 1
        return {"stdout": str(saved["count"])}
    cluster.on_render("node-1", "probe", render)
    cluster.on_render("node-1", "invalid-response", lambda call: {"disconnect": False})
`)
	runtime := New(context.Background(), cluster, Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	results := make(chan *simcore.CommandResult, 20)
	for range 20 {
		go func() { results <- runtime.HandleCommand("node-1", "probe") }()
	}
	counts := map[string]bool{}
	for range 20 {
		result := <-results
		if result.ExitCode != 0 {
			t.Fatal(result.Stderr)
		}
		counts[result.Stdout] = true
	}
	if len(counts) != 20 {
		t.Fatalf("callback counter has %d distinct values, want 20", len(counts))
	}
	broken := runtime.HandleCommand("node-1", "probe broken")
	if broken.ExitCode == 0 || !strings.Contains(broken.Stderr, "renderer failed") {
		t.Fatalf("error response = %+v", broken)
	}
	invalid := runtime.HandleCommand("node-1", "invalid-response")
	if invalid.ExitCode == 0 || !strings.Contains(invalid.Stderr, "mcs.on_render: unknown response field") || strings.Count(invalid.Stderr, "mcs.on_render") != 1 {
		t.Fatalf("invalid response = %+v, want one caller prefix and the field error", invalid)
	}
}

func TestBlockedCallbackDoesNotHoldClusterAndCancellationStopsIt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(entered)
		select {
		case <-request.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", fmt.Sprintf(`
load("mcs_runtime", "host")
def configure(cluster, config):
    def render(call):
        host.post_form(%q, {}, file_field="file", file_name="result.json", body="{}")
        return {"stdout": "unexpected"}
    cluster.on_render("node-1", "probe", render)
`, server.URL))
	cluster := mcs.NewClusterState("node-1")
	mcsrender.RegisterDefaults(cluster)
	runtime := New(ctx, cluster, Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	finished := make(chan *simcore.CommandResult, 1)
	go func() { finished <- runtime.HandleCommand("node-1", "probe") }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("callback did not start its HTTP request")
	}
	other := runtime.HandleCommand("mcs-scontrol", "scontrol ping")
	if other.ExitCode != 0 || !strings.Contains(other.Stdout, "UP") {
		t.Fatalf("unrelated command = %+v", other)
	}
	cancel()
	select {
	case result := <-finished:
		if result.ExitCode == 0 || !strings.Contains(result.Stderr, "canceled") {
			t.Fatalf("canceled callback = %+v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("callback ignored cancellation")
	}
}

func TestNativeHostIsAvailableInImportedRenderer(t *testing.T) {
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `load("sub/helper.star", "install")
def configure(cluster, config):
    install(cluster, config)
`)
	rendererFile(t, root, "sub/helper.star", `
load("mcs_runtime", "host")
def install(cluster, config):
    seen = {"count": 0}
    def render(call):
        seen["count"] += 1
        return {"stdout": "%s|%s|%s" % (seen["count"], host.decode_base64("bmF0aXZl"), call.node.id)}
    cluster.on_render("node-1", "probe", render)
`)
	runtime := New(context.Background(), mcs.NewClusterState("node-1"), Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1|native|node-1", "2|native|node-1"} {
		result := runtime.HandleCommand("node-1", "probe")
		if result.ExitCode != 0 || result.Stdout != want {
			t.Fatalf("callback=%+v, want %q", result, want)
		}
	}
}

func TestSDKLoaderCancelsImportedInitialization(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(entered)
		select {
		case <-request.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `load("sub/helper.star", "install")
def configure(cluster, config):
    install(cluster, config)
`)
	rendererFile(t, root, "sub/helper.star", fmt.Sprintf(`
load("mcs_runtime", "host")
host.post_form(%q, {}, file_field="file", file_name="result.json", body="{}")
def install(cluster, config):
    pass
`, server.URL))
	runtime := New(ctx, mcs.NewClusterState("node-1"), Options{})
	finished := make(chan error, 1)
	go func() { finished <- runtime.Load(root, "renderer.star", nil) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("imported initialization did not start")
	}
	cancel()
	select {
	case err := <-finished:
		if err == nil || !strings.Contains(err.Error(), "canceled") {
			t.Fatalf("initialization error=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("imported initialization ignored cancellation")
	}
}

func TestRendererSupportsExistingNativeHostImport(t *testing.T) {
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
load("mcs_runtime", "host")
def configure(cluster, config):
    cluster.on_render("node-1", "probe", lambda call: {"stdout": host.decode_base64("bmF0aXZl")})
`)
	runtime := New(t.Context(), mcs.NewClusterState("node-1"), Options{})
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	if result := runtime.HandleCommand("node-1", "probe"); result.ExitCode != 0 || result.Stdout != "native" {
		t.Fatalf("native import renderer = %+v", result)
	}
}

func TestRendererEnvironmentIsFrozenAndRequestScoped(t *testing.T) {
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
def configure(cluster, config):
    def render(call):
        if call.command == "env-probe mutate":
            call.env["CONFIG"] = "changed"
        return {"stdout": call.env.get("CONFIG", "<unset>")}
    cluster.on_render("node-1", "env-probe", render)
`)
	runtime := New(t.Context(), mcs.NewClusterState("node-1"), Options{})
	if runtime.NeedsCommandEnvironment() {
		t.Fatal("an unconfigured runtime requested environment capture")
	}
	if err := runtime.Load(root, "renderer.star", nil); err != nil {
		t.Fatal(err)
	}
	if !runtime.NeedsCommandEnvironment() {
		t.Fatal("configured renderer did not request environment capture")
	}
	for _, value := range []string{"quoted '\" 日本語\n", "second request"} {
		result := runtime.HandleCommandWithEnvironment("node-1", "env-probe", map[string]string{"CONFIG": value})
		if result.ExitCode != 0 || result.Stdout != value {
			t.Fatalf("renderer result = %+v, want %q", result, value)
		}
	}
	result := runtime.HandleCommand("node-1", "env-probe")
	if result.ExitCode != 0 || result.Stdout != "<unset>" {
		t.Fatalf("environment leaked into the next request: %+v", result)
	}
	result = runtime.HandleCommand("node-1", "env-probe mutate")
	if result.ExitCode == 0 || !strings.Contains(result.Stderr, "frozen") {
		t.Fatalf("mutable environment result = %+v", result)
	}
}

func TestRendererLoadBoundsTopLevelExecution(t *testing.T) {
	root := t.TempDir()
	rendererFile(t, root, "renderer.star", `
def spin():
    for _ in range(1000000000):
        pass
spin()
def configure(cluster, config):
    pass
`)
	runtime := New(t.Context(), mcs.NewClusterState("node-1"), Options{CallbackTimeout: time.Second})
	if err := runtime.Load(root, "renderer.star", nil); err == nil || (!strings.Contains(err.Error(), "too many steps") && !strings.Contains(err.Error(), "deadline exceeded")) {
		t.Fatalf("unbounded initialization result = %v", err)
	}
}

func TestQueuedRendererRetainsItsExecutionBudget(t *testing.T) {
	const budget = 200 * time.Millisecond
	runtime := New(t.Context(), mcs.NewClusterState("node-1"), Options{CallbackTimeout: budget})
	<-runtime.turn
	finished := make(chan error, 1)
	go func() {
		err := runtime.runRenderer("mcs.on_render node-1", func(*starlark.Thread) error { return nil })
		finished <- err
	}()
	// A queued callback must survive another callback holding the slot beyond its budget.
	select {
	case err := <-finished:
		t.Fatalf("queue wait consumed execution budget: %v", err)
	case <-time.After(2 * budget):
	}
	runtime.turn <- struct{}{}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("queued callback = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("queued callback did not run after the slot was released")
	}
}
