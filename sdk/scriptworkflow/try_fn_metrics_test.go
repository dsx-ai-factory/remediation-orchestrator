// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptworkflow

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type tryFnMetricHandler struct {
	counts map[string]int64
	tags   map[string]string
}

func (h tryFnMetricHandler) WithTags(tags map[string]string) client.MetricsHandler {
	merged := maps.Clone(h.tags)
	if merged == nil {
		merged = make(map[string]string)
	}
	maps.Copy(merged, tags)
	return tryFnMetricHandler{counts: h.counts, tags: merged}
}

func (h tryFnMetricHandler) Counter(name string) client.MetricsCounter {
	return tryFnMetricCounter(func(delta int64) {
		if name == scriptrt.MetricStarlarkFunctionCallsTotal || name == scriptrt.MetricStarlarkFunctionCallsFailed {
			key := fmt.Sprintf("%s/%s/%s", name, h.tags["function"], h.tags["use_result"])
			h.counts[key] += delta
		}
	})
}

func (tryFnMetricHandler) Gauge(name string) client.MetricsGauge {
	return client.MetricsNopHandler.Gauge(name)
}

func (tryFnMetricHandler) Timer(name string) client.MetricsTimer {
	return client.MetricsNopHandler.Timer(name)
}

type tryFnMetricCounter func(int64)

func (c tryFnMetricCounter) Inc(delta int64) { c(delta) }

var errTryFnInvalid = errors.New("invalid value")

type tryFnObject struct{}

func (*tryFnObject) Decode(_ workflow.Context, value string) (string, error) {
	if value == "bad" {
		return "", errTryFnInvalid
	}
	return value + "!", nil
}

func (obj *tryFnObject) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{"decode": scriptrt.MakeStarFn("Decode an object value.", []scriptrt.Param{{Name: "value", Doc: "Input."}}, []scriptrt.Return{{Name: "out", Doc: "Output."}}, obj.Decode)}
}

func tryFnRuntime(t *testing.T) *scriptrt.Runtime {
	t.Helper()
	obj := &tryFnObject{}
	return scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("example", scriptrt.ModuleFunc("API.", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
		return scriptrt.StarDict{
			"decode": scriptrt.MakeStarFn("Decode.", []scriptrt.Param{{Name: "value", Doc: "Input."}, {Name: "suffix", Doc: "Suffix.", Optional: true, Default: "!"}}, []scriptrt.Return{{Name: "out", Doc: "Output."}}, func(_ workflow.Context, value, suffix string) (string, error) {
				if value == "bad" {
					return "", errTryFnInvalid
				}
				return value + suffix, nil
			}),
			"object": scriptrt.MakeStarValue("An object.", obj),
			"invoke": scriptrt.MakeStarFn("Call an API callback.", []scriptrt.Param{{Name: "callback", Doc: "API function."}}, []scriptrt.Return{{Name: "out", Doc: "Output."}}, func(thread *starlark.Thread, callback starlark.Value) (string, error) {
				_, err := starlark.Call(thread, callback, starlark.Tuple{starlark.String("bad")}, nil)
				return "", err
			}),
			"bad_output": scriptrt.MakeStarFn("Unsupported output.", nil, []scriptrt.Return{{Name: "out", Doc: "Output."}}, func(workflow.Context) (complex128, error) {
				return 1 + 2i, nil
			}),
			"wait": scriptrt.MakeStarFn("Wait for cancellation.", []scriptrt.Param{{Name: "outcome", Doc: "Outcome."}}, []scriptrt.Return{{Name: "out", Doc: "Output."}}, func(ctx workflow.Context, outcome string) (string, error) {
				err := workflow.Sleep(ctx, time.Hour)
				if outcome == "success" {
					return "after cancel", nil
				}
				return "", err
			}),
			"child": scriptrt.MakeStarFn("Cancel a child context.", nil, []scriptrt.Return{{Name: "out", Doc: "Output."}}, func(ctx workflow.Context) (string, error) {
				child, cancel := workflow.WithCancel(ctx)
				cancel()
				return "", workflow.Sleep(child, time.Second)
			}),
		}
	}, scriptrt.MakeStarType("An object.", obj)))))
}

func tryFnRows(api, failureLabel string, mainFailure bool) map[string]int64 {
	rows := map[string]int64{
		scriptrt.MetricStarlarkFunctionCallsTotal + "/main/":        1,
		scriptrt.MetricStarlarkFunctionCallsTotal + "/" + api + "/": 1,
	}
	if failureLabel != "" {
		rows[scriptrt.MetricStarlarkFunctionCallsFailed+"/"+api+"/"+failureLabel] = 1
	}
	if mainFailure {
		rows[scriptrt.MetricStarlarkFunctionCallsFailed+"/"+api+"/false"] = 1
		rows[scriptrt.MetricStarlarkFunctionCallsFailed+"/main/false"] = 1
	}
	return rows
}

func TestTryFn_PublicEntryPointResultsAndMetrics(t *testing.T) {
	for _, tc := range []struct {
		name, expression, api, want, wantError, failureLabel string
		mainFailure, cancelRoot                              bool
	}{
		{"ordinary", `example.decode("ok")`, "example.decode", "ok!", "", "", false, false},
		{"ordinary error", `example.decode("bad")`, "example.decode", "", "error in example.decode: invalid value", "", true, false},
		{"legacy success", `example.decode("ok", suffix="!", maestro={"use_result": True}).value`, "example.decode", "ok!", "", "", false, false},
		{"try success forwarded", `try_fn(example.decode, "ok", suffix="!").value`, "example.decode", "ok!", "", "", false, false},
		{"try expanded", `try_fn(example.decode, *("ok",), **{"suffix": "!"}).value`, "example.decode", "ok!", "", "", false, false},
		{"legacy error", `example.decode("bad", maestro={"use_result": True}).error`, "example.decode", "invalid value", "", "true", false, false},
		{"try error", `try_fn(example.decode, "bad").error`, "example.decode", "invalid value", "", "false", false, false},
		{"legacy output conversion", `example.bad_output(maestro={"use_result": True}).error`, "example.bad_output", "couldn't convert return value", "", "true", false, false},
		{"try output conversion", `try_fn(example.bad_output).error`, "example.bad_output", "couldn't convert return value", "", "false", false, false},
		{"legacy method success", `example.object.decode("ok", maestro={"use_result": True}).value`, "example.object.decode", "ok!", "", "", false, false},
		{"try method success", `try_fn(example.object.decode, "ok").value`, "example.object.decode", "ok!", "", "", false, false},
		{"legacy method error", `example.object.decode("bad", maestro={"use_result": True}).error`, "example.object.decode", "invalid value", "", "true", false, false},
		{"try method error", `try_fn(example.object.decode, "bad").error`, "example.object.decode", "invalid value", "", "false", false, false},
		{"try binding error", `try_fn(example.decode)`, "example.decode", "", `missing required argument "value"`, "", true, false},
		{"try input error", `try_fn(example.decode, [1])`, "example.decode", "", "couldn't convert", "", true, false},
		{"try mixed keyword", `try_fn(example.decode, "ok", maestro={"use_result": True})`, "", "", "maestro cannot be supplied", "", false, false},
		{"legacy child cancellation", `example.child(maestro={"use_result": True}).error`, "example.child", "canceled", "", "true", false, false},
		{"try child cancellation", `try_fn(example.child).error`, "example.child", "canceled", "", "false", false, false},
		{"legacy root cancellation error", `example.wait("error", maestro={"use_result": True}).error`, "example.wait", "canceled", "", "true", false, true},
		{"try root cancellation error", `try_fn(example.wait, "error").error`, "example.wait", "canceled", "", "false", false, true},
		{"legacy root cancellation success", `example.wait("success", maestro={"use_result": True}).value`, "example.wait", "after cancel", "", "", false, true},
		{"try root cancellation success", `try_fn(example.wait, "success").value`, "example.wait", "after cancel", "", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := map[string]int64{}
			var suite testsuite.WorkflowTestSuite
			suite.SetMetricsHandler(tryFnMetricHandler{counts: counts})
			env := suite.NewTestWorkflowEnvironment()
			if tc.cancelRoot {
				env.RegisterDelayedCallback(env.CancelWorkflow, time.Millisecond)
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				rt := tryFnRuntime(t)
				ses, err := rt.LoadScript(&scriptrt.Script{Name: "parity.star", Contents: "def main():\n    return " + tc.expression}, scriptrt.WithWorkflowContext(ctx))
				if err != nil {
					return err
				}
				fn, err := ses.GetGlobal("main")
				if err != nil {
					return err
				}
				handle, err := ses.Execute(fn, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx), scriptrt.WithFunctionHooks(CreateFunctionCallMetricHook()), scriptrt.WithFunctionReturnHooks(CreateFunctionErrorMetricHook()))
				if tc.wantError != "" {
					if err == nil || !strings.Contains(err.Error(), tc.wantError) {
						return fmt.Errorf("error = %v, want %q", err, tc.wantError)
					}
					if tc.name == "ordinary error" && !errors.Is(err, errTryFnInvalid) {
						return fmt.Errorf("ordinary error lost its cause: %v", err)
					}
					return nil
				}
				if err != nil {
					return err
				}
				got := fmt.Sprint(handle.Value())
				if got != tc.want && !strings.Contains(got, tc.want) {
					return fmt.Errorf("value = %q, want %q", got, tc.want)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			want := map[string]int64{scriptrt.MetricStarlarkFunctionCallsTotal + "/main/": 1}
			if tc.api != "" {
				want = tryFnRows(tc.api, tc.failureLabel, tc.mainFailure)
			} else if tc.wantError != "" {
				want[scriptrt.MetricStarlarkFunctionCallsFailed+"/main/false"] = 1
			}
			if !reflect.DeepEqual(counts, want) {
				t.Fatalf("metric rows = %v, want %v", counts, want)
			}
		})
	}
}

func TestTryFn_MetricCallerIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, script, wantError, wantResult string
		want                                map[string]int64
	}{
		{
			name: "nested callback",
			script: `def main():
    return try_fn(example.invoke, example.decode).error`,
			want: map[string]int64{
				scriptrt.MetricStarlarkFunctionCallsTotal + "/main/":                 1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.invoke/":       1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.decode/":       1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.decode/false": 1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.invoke/false": 1,
			},
		},
		{
			name: "caught callback followed by raised call",
			script: `def inner(x):
    try_fn(example.decode, x)
    return example.decode(x)
def main():
    return try_fn(example.invoke, inner).error`,
			want: map[string]int64{
				scriptrt.MetricStarlarkFunctionCallsTotal + "/main/":                 1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/inner/":                1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.invoke/":       1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.decode/":       2,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.decode/false": 2,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/inner/false":          1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.invoke/false": 1,
			},
		},
		{
			name:       "binding error in nested callback",
			wantResult: "missing required",
			script: `def inner(x):
    try_fn(example.decode)
    return x
def main():
    return try_fn(example.invoke, inner).error`,
			want: map[string]int64{
				scriptrt.MetricStarlarkFunctionCallsTotal + "/main/":                 1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/inner/":                1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.invoke/":       1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.decode/":       1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.decode/false": 1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/inner/false":          1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.invoke/false": 1,
			},
		},
		{
			name: "recursive API callback failure",
			script: `def inner(x):
    return example.invoke(example.decode)
def main():
    return try_fn(example.invoke, inner).error`,
			want: map[string]int64{
				scriptrt.MetricStarlarkFunctionCallsTotal + "/main/":                 1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/inner/":                1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.invoke/":       2,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.decode/":       1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.decode/false": 1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.invoke/false": 2,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/inner/false":          1,
			},
		},
		{
			name: "native builtin callback",
			script: `def main():
    return try_fn(sorted, ["bad"], key=example.decode)`,
			wantError: "error in example.decode: invalid value",
			want: map[string]int64{
				scriptrt.MetricStarlarkFunctionCallsTotal + "/main/":                 1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/sorted/":               1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.decode/":       1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.decode/false": 1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/sorted/false":         1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/main/false":           1,
			},
		},
		{
			name: "same-named script function",
			script: `def try_fn():
    return example.decode("bad")
def main():
    return try_fn()`,
			wantError: "error in example.decode: invalid value",
			want: map[string]int64{
				scriptrt.MetricStarlarkFunctionCallsTotal + "/main/":                 1,
				scriptrt.MetricStarlarkFunctionCallsTotal + "/example.decode/":       1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/example.decode/false": 1,
				scriptrt.MetricStarlarkFunctionCallsFailed + "/main/false":           1,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := map[string]int64{}
			var suite testsuite.WorkflowTestSuite
			suite.SetMetricsHandler(tryFnMetricHandler{counts: counts})
			env := suite.NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ses, err := tryFnRuntime(t).LoadScript(&scriptrt.Script{Name: "caller.star", Contents: tc.script}, scriptrt.WithWorkflowContext(ctx))
				if err != nil {
					return err
				}
				fn, err := ses.GetGlobal("main")
				if err != nil {
					return err
				}
				handle, err := ses.Execute(fn, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx), scriptrt.WithFunctionHooks(CreateFunctionCallMetricHook()), scriptrt.WithFunctionReturnHooks(CreateFunctionErrorMetricHook()))
				if tc.wantError != "" {
					if err == nil || !strings.Contains(err.Error(), tc.wantError) {
						return fmt.Errorf("error = %v, want %q", err, tc.wantError)
					}
					return nil
				}
				if err != nil {
					return err
				}
				wantResult := tc.wantResult
				if wantResult == "" {
					wantResult = "invalid value"
				}
				if got := fmt.Sprint(handle.Value()); !strings.Contains(got, wantResult) {
					return fmt.Errorf("result = %q, want %q", got, wantResult)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(counts, tc.want) {
				t.Fatalf("metric rows = %v, want %v", counts, tc.want)
			}
		})
	}
}

func TestTryFn_MetadataRejectsAPICall(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := tryFnRuntime(t).LoadScript(&scriptrt.Script{Name: "metadata.star", Contents: `try_fn(example.decode, "bad")`}, scriptrt.WithWorkflowContext(ctx), scriptrt.WithMetadataValidationSession())
		if err == nil || !strings.Contains(err.Error(), "not allowed while collecting script metadata") {
			return fmt.Errorf("metadata error = %v", err)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}
