// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestDynamicSpecRejectsRegistrationsOutsideItsNamespace(t *testing.T) {
	t.Parallel()

	actFn := func(context.Context, struct{}) (*struct{}, error) { return nil, nil }
	// Bodies differ on purpose: sameFunc compares code pointers, and identical
	// func literals can be merged into one.
	otherActFn := func(context.Context, struct{}) (*struct{}, error) { return &struct{}{}, nil }
	wfFn := func(workflow.Context) error { return nil }
	otherWfFn := func(workflow.Context) error { return errors.New("different body") }

	tests := []struct {
		name     string
		register func(w worker.Worker)
		// wantErr lists substrings the load error must contain; empty means
		// the spec must load.
		wantErr []string
	}{
		{
			name: "own prefix loads",
			register: func(w worker.Worker) {
				w.RegisterActivity("fake/do_thing", actFn)
				w.RegisterWorkflow("fake/run_thing", wfFn)
			},
		},
		{
			name:     "foreign activity prefix is refused",
			register: func(w worker.Worker) { w.RegisterActivity("other/do_thing", actFn) },
			wantErr:  []string{`"other/do_thing"`, `look up module "other"`, `spec "fake"`},
		},
		{
			name:     "bare activity name is refused",
			register: func(w worker.Worker) { w.RegisterActivity("do_thing", actFn) },
			wantErr:  []string{`"do_thing"`, "without a module prefix", `spec "fake"`},
		},
		{
			name:     "foreign workflow prefix is refused",
			register: func(w worker.Worker) { w.RegisterWorkflow("other/run_thing", wfFn) },
			wantErr:  []string{`"other/run_thing"`, `look up module "other"`},
		},
		{
			// Bare workflow names route through the registered LegacyWorkflowNames.
			name:     "bare legacy workflow name loads",
			register: func(w worker.Worker) { w.RegisterWorkflow("run_thing", wfFn) },
		},
		{
			// RegisterRenamedActivity registers one function under the legacy
			// and the canonical prefix; the legacy twin is tolerated.
			name: "legacy alias of an own-prefix activity loads",
			register: func(w worker.Worker) {
				w.RegisterActivity("fake/do_thing", actFn)
				w.RegisterActivity("legacy/do_thing", actFn)
			},
		},
		{
			// Workflows have no rename helper, so the same function under a
			// foreign prefix is refused rather than tolerated as an alias.
			name: "same workflow function under a foreign prefix is refused",
			register: func(w worker.Worker) {
				w.RegisterWorkflow("fake/run_thing", wfFn)
				w.RegisterWorkflow("legacy/run_thing", wfFn)
			},
			wantErr: []string{`"legacy/run_thing"`, `look up module "legacy"`},
		},
		{
			name: "foreign workflow prefix with a different function is refused",
			register: func(w worker.Worker) {
				w.RegisterWorkflow("fake/run_thing", wfFn)
				w.RegisterWorkflow("other/run_thing", otherWfFn)
			},
			wantErr: []string{`"other/run_thing"`, `look up module "other"`},
		},
		{
			name: "foreign prefix with a different function is refused",
			register: func(w worker.Worker) {
				w.RegisterActivity("fake/do_thing", actFn)
				w.RegisterActivity("other/do_thing", otherActFn)
			},
			wantErr: []string{`"other/do_thing"`, `look up module "other"`},
		},
		{
			// The guard compares against "fake/", not "fake": a prefix that
			// merely extends the module name routes to another module.
			name: "prefix extending the module name is refused",
			register: func(w worker.Worker) {
				w.RegisterActivity("fakes/do_thing", actFn)
				w.RegisterWorkflow("fakes/run_thing", wfFn)
			},
			wantErr: []string{`"fakes/do_thing"`, `"fakes/run_thing"`, `look up module "fakes"`},
		},
		{
			// Only functions can be the renamed twin: equal non-function
			// values, such as a struct registered as an activity, are not an
			// alias.
			name: "non-function registered under two prefixes is refused",
			register: func(w worker.Worker) {
				handler := &struct{ n int }{}
				w.RegisterActivity("fake/do_thing", handler)
				w.RegisterActivity("legacy/do_thing", handler)
			},
			wantErr: []string{`"legacy/do_thing"`, `look up module "legacy"`},
		},
		{
			// A bare name beside its prefixed twin is not the renamed-alias
			// shape: without a slash there is no short name to match, and the
			// router could not dispatch the bare name anyway.
			name: "bare name beside its prefixed twin is refused",
			register: func(w worker.Worker) {
				w.RegisterActivity("fake/do_thing", actFn)
				w.RegisterActivity("do_thing", actFn)
			},
			wantErr: []string{`"do_thing"`, "without a module prefix"},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			parsed, err := NewConfigFromTOML("[modules.fake]\n")
			if err != nil {
				t.Fatalf("NewConfigFromTOML failed: %v", err)
			}
			spec := NewModuleSpecNoConfig("fake", func(_ *ParsedTOMLConfig, _ ModuleInfra, _ *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
				tt.register(w)
				return fakeModule{}, nil
			})(parsed, NoopModuleInfra())

			_, err = modules.NewLoader(spec).LoadByName("fake")
			if len(tt.wantErr) == 0 {
				if err != nil {
					t.Fatalf("LoadByName(fake) failed: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("LoadByName(fake) succeeded, want error containing %q", tt.wantErr)
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err.Error(), want)
				}
			}
		})
	}
}

// TestNamespaceGuardFailsLoudUnderLoadAll pins the property production relies
// on: LoadAll swallows ErrDependencyNotConfigured, so a namespace violation
// must not read as one, or the module would vanish from every tenant without
// an error.
func TestNamespaceGuardFailsLoudUnderLoadAll(t *testing.T) {
	t.Parallel()

	actFn := func(context.Context, struct{}) (*struct{}, error) { return nil, nil }
	parsed, err := NewConfigFromTOML("[modules.fake]\n")
	if err != nil {
		t.Fatalf("NewConfigFromTOML failed: %v", err)
	}
	spec := NewModuleSpecNoConfig("fake", func(_ *ParsedTOMLConfig, _ ModuleInfra, _ *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		w.RegisterActivity("other/do_thing", actFn)
		return fakeModule{}, nil
	})(parsed, NoopModuleInfra())

	features, err := modules.NewLoader(spec).LoadAll()
	if err == nil {
		t.Fatalf("LoadAll returned %d features and no error; the namespace violation was swallowed", len(features))
	}
	if errors.Is(err, modules.ErrDependencyNotConfigured) {
		t.Errorf("namespace guard error reads as a missing dependency, which LoadAll skips silently: %v", err)
	}
	if !strings.Contains(err.Error(), `"other/do_thing"`) {
		t.Errorf("error %q does not name the offending registration", err)
	}
}

// TestNamespaceGuardOrdersOffendersDeterministically pins the sort. Go
// randomizes map iteration per range, so without it the joined message would
// reorder between runs and the same misconfiguration would produce a
// different CI failure each time. Repeating the call makes an unsorted
// implementation fail rather than pass one run in a hundred.
func TestNamespaceGuardOrdersOffendersDeterministically(t *testing.T) {
	t.Parallel()

	actFn := func(context.Context, struct{}) (*struct{}, error) { return nil, nil }
	wfFn := func(workflow.Context) error { return nil }
	want := []string{`"alpha/do_thing"`, `"zeta/do_thing"`, `"beta/run_thing"`}

	for i := range 100 {
		cw := newCapturingWorker()
		cw.RegisterActivity("zeta/do_thing", actFn)
		cw.RegisterActivity("alpha/do_thing", actFn)
		cw.RegisterWorkflow("beta/run_thing", wfFn)

		err := cw.checkPrefixes("fake")
		if err == nil {
			t.Fatal("checkPrefixes accepted three foreign prefixes")
		}
		// Activities sort before workflows, then by key, because the entries
		// carry their kind as a prefix.
		at := -1
		for _, key := range want {
			found := strings.Index(err.Error(), key)
			if found < 0 {
				t.Fatalf("run %d: error %q does not name %s", i, err.Error(), key)
			}
			if found < at {
				t.Fatalf("run %d: %s is out of order in %q", i, key, err.Error())
			}
			at = found
		}
	}
}
