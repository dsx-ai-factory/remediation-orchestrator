// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestCapturingWorker_RecordsRegistrations(t *testing.T) {
	t.Parallel()

	cw := newCapturingWorker()

	actFn := func(ctx context.Context, in struct{}) (*struct{}, error) { return nil, nil }
	wfFn := func(workflow.Context) error { return nil }

	cw.RegisterActivity("mod/act1", actFn)
	cw.RegisterActivity("mod/act2", actFn)
	cw.RegisterWorkflow("mod/wf1", wfFn)

	if len(cw.activities) != 2 {
		t.Fatalf("expected 2 activities, got %d", len(cw.activities))
	}
	if len(cw.workflows) != 1 {
		t.Fatalf("expected 1 workflow, got %d", len(cw.workflows))
	}
}

func TestCapturingWorker_StrippedActivities(t *testing.T) {
	t.Parallel()

	cw := newCapturingWorker()
	cw.RegisterActivity("mymod/do_thing", "fn1")
	cw.RegisterActivity("mymod/do_other", "fn2")
	cw.RegisterActivity("othermod/unrelated", "fn3")

	stripped := cw.StrippedActivities("mymod")

	if _, ok := stripped["do_thing"]; !ok {
		t.Error("expected key 'do_thing' after stripping prefix 'mymod/'")
	}
	if _, ok := stripped["do_other"]; !ok {
		t.Error("expected key 'do_other' after stripping prefix 'mymod/'")
	}
	// Key with a different prefix is kept as-is (TrimPrefix is a no-op).
	if _, ok := stripped["othermod/unrelated"]; !ok {
		t.Error("expected key 'othermod/unrelated' (no prefix match, kept as-is)")
	}
	if len(stripped) != 3 {
		t.Errorf("expected 3 entries, got %d", len(stripped))
	}
}

func TestCapturingWorker_StrippedWorkflows(t *testing.T) {
	t.Parallel()

	cw := newCapturingWorker()
	cw.RegisterWorkflow("mymod/run_job", func(workflow.Context) error { return nil })

	stripped := cw.StrippedWorkflows("mymod")

	if _, ok := stripped["run_job"]; !ok {
		t.Error("expected key 'run_job' after stripping prefix 'mymod/'")
	}
}

func TestCapturingWorker_RegisterWorkflowAcceptsSupportedShapes(t *testing.T) {
	t.Parallel()

	cw := newCapturingWorker()
	cw.RegisterWorkflow("mymod/typed", func(workflow.Context, struct{ Input string }) (*struct{ Output string }, error) {
		return nil, nil
	})
	cw.RegisterWorkflow("mymod/no_input_result", func(workflow.Context) (*struct{ Output string }, error) {
		return nil, nil
	})
	cw.RegisterWorkflow("mymod/no_input", func(workflow.Context) error { return nil })

	if len(cw.workflows) != 3 {
		t.Fatalf("expected 3 workflows, got %d", len(cw.workflows))
	}
}

func TestCapturingWorker_RegisterWorkflowRejectsUnsupportedShapes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		wf   any
	}{
		{name: "nil workflow", wf: nil},
		{name: "missing workflow context", wf: func() {}},
		{name: "activity shape", wf: func(context.Context, struct{}) (*struct{}, error) { return nil, nil }},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			defer func() {
				r := recover()
				if r == nil {
					t.Fatal("expected unsupported workflow shape to panic")
				}
				msg := fmt.Sprint(r)
				for _, want := range []string{
					`dynamic workflow "mymod/bad"`,
					"unsupported function shape",
					"func(workflow.Context, InputStruct) (*OutputStruct, error)",
					"func(workflow.Context) (*OutputStruct, error)",
					"func(workflow.Context) error",
				} {
					if !strings.Contains(msg, want) {
						t.Fatalf("panic %q does not contain %q", msg, want)
					}
				}
			}()

			cw := newCapturingWorker()
			cw.RegisterWorkflow("mymod/bad", tc.wf)
		})
	}
}

type fakeModule struct{}

func (fakeModule) Doc() string                                                  { return "" }
func (fakeModule) ToStarDict(*scriptrt.Session, *slog.Logger) scriptrt.StarDict { return nil }

var _ scriptrt.Module = fakeModule{}

func TestCapturingWorker_RoundTrip(t *testing.T) {
	t.Parallel()

	actFn := func(ctx context.Context, in struct{}) (*struct{}, error) { return nil, nil }

	spec := modules.ModuleSpec{
		Name: "fake",
		Load: func(l *modules.Loader) (modules.ModuleFeatures, error) {
			cw := newCapturingWorker()
			cw.RegisterActivity("fake/my_activity", actFn)

			return modules.ModuleFeatures{
				Name:       "fake",
				Module:     fakeModule{},
				Activities: modules.NewActivities(cw.StrippedActivities("fake")),
				Workflows:  modules.NewWorkflows(cw.StrippedWorkflows("fake")),
			}, nil
		},
	}

	l := modules.NewLoader(spec)

	features, err := l.LoadByName("fake")
	if err != nil {
		t.Fatalf("LoadByName failed: %v", err)
	}

	fn, ok := features.Activities.Get("my_activity")
	if !ok {
		t.Fatal("expected to find activity 'my_activity' via short name")
	}
	if fn == nil {
		t.Fatal("expected non-nil activity function")
	}
}

func TestCapturingWorker_TaskQueueIsNotRuntimeState(t *testing.T) {
	t.Parallel()

	cw := newCapturingWorker()
	if got := cw.TaskQueue(); got != "" {
		t.Fatalf("TaskQueue() = %q, want empty", got)
	}
}
