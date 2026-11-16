// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// registrationScript ticks the smoke spec with and without its own
// run_selection_tag
const registrationScript = scopeScript + `
def run_tagged_as_cataloged():
    touchless.run_pipeline(dict(SPEC, run_selection_tag = "e2e_touchless_pipeline"))

def run_mistagged():
    touchless.run_pipeline(dict(SPEC, run_selection_tag = "e2e_touchless_spec_pipeline"))
`

// runLiveEntry runs entry as the live pipeline's registered workflow
func runLiveEntry(t *testing.T, cluster *fakeCluster, entry string) error {
	t.Helper()
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("touchless", New(cluster.deps()))))
	live := pipeline.TouchlessPipelineScope()
	return runScriptEntrypoint(rt, registrationScript, entry, func(ctx workflow.Context) workflow.Context {
		return runningWorkflowCtx(ctx, live.ScriptName, live.EntrypointName)
	})
}

// a live tick records its pipeline and spec before any other effect, from
// either primitive that opens a tick
func TestLiveTickRegistersItsPipelineFirst(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"tick_one", "run_live"} {
		entry := entry
		t.Run(entry, func(t *testing.T) {
			t.Parallel()
			cluster := newFakeCluster().withRole("screening", "n1", "n2")
			if err := runLiveEntry(t, cluster, entry); err != nil {
				t.Fatal(err)
			}
			if len(cluster.calls) == 0 || cluster.calls[0] != "register_pipeline" {
				t.Fatalf("calls = %v, want register_pipeline first", cluster.calls)
			}
			if len(cluster.registered) != 1 {
				t.Fatalf("registered = %+v, want one registration", cluster.registered)
			}
			got := cluster.registered[0]
			if got.Scope != pipeline.TouchlessPipelineScope() || got.ScriptID != testScriptID || got.Name != "touchless" {
				t.Errorf("registered %s/%s script %s name %q, want the live workflow, the running script version, and the spec's name",
					got.Scope.ScriptName, got.Scope.EntrypointName, got.ScriptID, got.Name)
			}
			// no spec tag: the catalog entry's
			if got.RunSelectionTag != pipeline.E2ETouchlessPipelineTag {
				t.Errorf("tag = %q, want the catalog's %q", got.RunSelectionTag, pipeline.E2ETouchlessPipelineTag)
			}
			var raw map[string]any
			if err := json.Unmarshal(got.Spec, &raw); err != nil || raw["name"] != "touchless" {
				t.Fatalf("spec = %s (%v), want the raw spec dict", got.Spec, err)
			}
		})
	}
}

// a dry tick records nothing, so it writes no registry row of its own
func TestDryTickRegistersNothing(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"open_tick", "run_dry"} {
		entry := entry
		t.Run(entry, func(t *testing.T) {
			t.Parallel()
			cluster := newFakeCluster().withRole("screening", "n1", "n2")
			if err := runLiveEntry(t, cluster, entry); err != nil {
				t.Fatal(err)
			}
			if len(cluster.registered) != 0 || slices.Contains(cluster.calls, "register_pipeline") || len(cluster.runScopes) != 0 {
				t.Errorf("registered %+v, runs minted %v; want neither from a dry tick", cluster.registered, cluster.runScopes)
			}
		})
	}
}

// a refused registration, a taken name or a database fault alike, stops
// the tick before any other effect
func TestRegistrationFailureFailsTheTick(t *testing.T) {
	t.Parallel()
	for _, entry := range []string{"tick_one", "run_live"} {
		entry := entry
		t.Run(entry, func(t *testing.T) {
			t.Parallel()
			cluster := newFakeCluster().withRole("screening", "n1", "n2")
			cluster.registerErr = errors.New(`pipeline name "touchless" is already registered by other.star/run; rename one`)
			err := runLiveEntry(t, cluster, entry)
			if err == nil || !strings.Contains(err.Error(), "already registered by other.star/run") {
				t.Fatalf("error = %v, want the registration failure", err)
			}
			if !slices.Equal(cluster.calls, []string{"register_pipeline"}) {
				t.Errorf("calls = %v, want nothing after the failed registration", cluster.calls)
			}
		})
	}
}

func TestTickRegistersTheSpecsOwnTag(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster().withRole("screening", "n1", "n2")
	if err := runLiveEntry(t, cluster, "run_tagged_as_cataloged"); err != nil {
		t.Fatal(err)
	}
	if len(cluster.registered) != 1 || cluster.registered[0].RunSelectionTag != pipeline.E2ETouchlessPipelineTag {
		t.Fatalf("registered = %+v, want the spec's tag", cluster.registered)
	}
}

// views still select the live pipeline's runs by its catalog tag, so a
// spec tagging them otherwise fails the tick before any effect
func TestTickRefusesASpecTagThatDiffersFromTheCatalogs(t *testing.T) {
	t.Parallel()
	cluster := newFakeCluster().withRole("screening", "n1", "n2")
	err := runLiveEntry(t, cluster, "run_mistagged")
	if err == nil || !strings.Contains(err.Error(), "spec run_selection_tag") {
		t.Fatalf("error = %v, want the tag mismatch refused", err)
	}
	if len(cluster.calls) != 0 {
		t.Errorf("calls = %v, want no capability reached", cluster.calls)
	}
}

// a tick recorded before registration existed replays without it
func TestRegistrationIsVersionGated(t *testing.T) {
	t.Parallel()
	for name, version := range map[string]workflow.Version{"recorded before": workflow.DefaultVersion, "recorded after": 1} {
		name, version := name, version
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cluster := newFakeCluster().withRole("screening", "n1", "n2")
			module := New(cluster.deps())
			spec, err := module.resolveSpec(engineRootDict())
			if err != nil {
				t.Fatal(err)
			}
			scope := liveScope(t)
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.OnGetVersion(pipelineRegistrationChangeID, workflow.DefaultVersion, 1).Return(version)
			wf := func(ctx workflow.Context) error {
				_, tickErr := module.beginTick(ctx, spec, scope, false)
				return tickErr
			}
			env.RegisterWorkflow(wf)
			env.ExecuteWorkflow(wf)
			if err = env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if registered := len(cluster.registered) == 1; registered != (version == 1) {
				t.Errorf("registered = %+v at version %d", cluster.registered, version)
			}
		})
	}
}

// declared empty is refused here, at load: past the parser an empty tag
// means undeclared
func TestSpecRunSelectionTag(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		tag  any
		want string
	}{
		"empty":        {"", "run_selection_tag is empty"},
		"blank":        {" ", "run_selection_tag is empty"},
		"not a string": {[]any{"e2e_touchless_pipeline"}, "run_selection_tag must be a string"},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dict := engineRootDict()
			dict["run_selection_tag"] = tc.tag
			if _, err := New(Deps{}).resolveSpec(dict); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("resolveSpec error = %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("declared", func(t *testing.T) {
		t.Parallel()
		dict := engineRootDict()
		dict["run_selection_tag"] = "e2e_touchless_pipeline"
		spec, err := New(Deps{}).resolveSpec(dict)
		if err != nil {
			t.Fatal(err)
		}
		if spec.runSelectionTag != "e2e_touchless_pipeline" {
			t.Fatalf("tag = %q", spec.runSelectionTag)
		}
	})
}

// the encoding is the dict as the script wrote it: two dicts differing in
// one knob are two specs, and key order never matters
func TestSpecEncodingIsTheRawDict(t *testing.T) {
	t.Parallel()
	module := New(Deps{})
	first, err := module.resolveSpec(engineRootDict())
	if err != nil {
		t.Fatal(err)
	}
	again, err := module.resolveSpec(engineRootDict())
	if err != nil {
		t.Fatal(err)
	}
	knobbed := engineRootDict()
	knobbed["phases"].([]any)[0].(map[string]any)["max_test_runs"] = 3
	changed, err := module.resolveSpec(knobbed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.encoded, again.encoded) || bytes.Equal(first.encoded, changed.encoded) {
		t.Fatalf("encodings = %s, %s, %s; want equal dicts equal and a changed knob different", first.encoded, again.encoded, changed.encoded)
	}
}
