// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

var errModuleBug = errors.New("module bug")

type functionModule struct{}

func (functionModule) Doc() string           { return "Calls script functions." }
func (functionModule) StarTypes() []StarType { return nil }
func (functionModule) Bindings() StarDict {
	return StarDict{
		"retry": MakeStarFn("Call a retry function.",
			[]Param{{Name: "fn", Doc: "The function.", Optional: true, Default: nil}},
			[]Return{{Name: "again", Doc: "Its result."}},
			func(ctx workflow.Context, fn func(workflow.Context, string) (bool, error)) (string, error) {
				if fn == nil {
					return "no function", nil
				}
				again, err := fn(ctx, "node-1")
				return fmt.Sprint(again), err
			}),
		"both": MakeStarFn("Call two functions in coroutines of their own.",
			[]Param{{Name: "fns", Doc: "The functions."}},
			[]Return{{Name: "names", Doc: "Their results."}},
			func(ctx workflow.Context, fns Dict[string, FuncOrValue[func(workflow.Context) (any, error)]]) (string, error) {
				got := make([]string, len(fns))
				wg := workflow.NewWaitGroup(ctx)
				var failed error
				for i, item := range fns {
					if item.Value.Func == nil {
						got[i] = fmt.Sprintf("%s=%v", item.Key, item.Value.Value)
						continue
					}
					wg.Add(1)
					workflow.Go(ctx, func(ctx workflow.Context) {
						defer wg.Done()
						value, err := item.Value.Func(ctx)
						if err != nil {
							failed = err
						}
						got[i] = fmt.Sprintf("%s=%v", item.Key, value)
					})
				}
				wg.Wait(ctx)
				return strings.Join(got, " "), failed
			}),
		"change": MakeStarFn("Call a function with two arguments.",
			[]Param{{Name: "fn", Doc: "The function."}},
			[]Return{{Name: "seen", Doc: "Its result."}},
			func(ctx workflow.Context, fn func(workflow.Context, string, string) (any, error)) (string, error) {
				seen, err := fn(ctx, "before", "after")
				return fmt.Sprint(seen), err
			}),
		"later": MakeStarFn("Call a function after this call returned.",
			[]Param{{Name: "fn", Doc: "The function."}}, nil,
			func(ctx workflow.Context, fn func(workflow.Context) error) error {
				workflow.Go(ctx, func(ctx workflow.Context) {
					if err := errors.Join(workflow.Sleep(ctx, 1), fn(ctx)); err != nil {
						panic(err)
					}
				})
				return nil
			}),
		"captured": MakeStarFn("Report whether a command collects the output.", nil,
			[]Return{{Name: "captured", Doc: "Whether it does."}},
			func(thread *starlark.Thread) (bool, error) { return IsREPLPrintCaptureEnabled(thread), nil }),
		"boom": MakeStarFn("Panic.", nil, nil, func() error { panic(errModuleBug) }),
		"pause": MakeStarFn("Let the other coroutines run.", nil, nil,
			func(ctx workflow.Context) error { return workflow.Sleep(ctx, 1) }),
	}
}

func TestModuleCallsScriptFunction(t *testing.T) {
	tests := map[string]struct {
		body, want, wantErr string
	}{
		"gets the arguments": {body: `return m.retry(fn = lambda node: node == "node-1")`, want: "true"},
		"may take none":      {body: `return m.change(lambda: "none")`, want: "none"},
		"must not take some": {body: `return m.change(lambda after: after)`, wantErr: "accepts 1 positional argument (2 given)"},
		"is optional":        {body: `return m.retry()`, want: "no function"},
		"accepts None":       {body: `return m.retry(fn = None)`, want: "no function"},
		"wrong result":       {body: `return m.retry(fn = lambda node: "yes")`, wantErr: "function lambda: must return bool, got string"},
		"no result":          {body: `return m.retry(fn = lambda node: None)`, wantErr: "function lambda: must return bool, got NoneType"},
		"too many arguments": {body: `return m.retry(fn = lambda a, b: True)`, wantErr: "missing 1 argument (b)"},
		"not a function":     {body: `return m.retry(fn = "yes")`, wantErr: "expected function, got string"},
		"fails":              {body: `return m.retry(fn = lambda node: fail("broken"))`, wantErr: "broken"},
		"in coroutines, dict in order": {
			body: "def slow():\n        m.pause()\n        return 1\n    return m.both({'z': slow, 'b': 2, 'a': lambda: slow() + 2})",
			want: "z=1 b=2 a=3",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rt := NewRuntimeWithModules(slogt.New(t), NewModules(WithModule("m", functionModule{})))
			session, err := rt.LoadScript(&Script{Name: "main.star", Contents: "def main():\n    " + tt.body + "\n"})
			if err != nil {
				t.Fatal(err)
			}
			main, err := session.GetGlobal("main")
			if err != nil {
				t.Fatal(err)
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				handle, runErr := session.Execute(main, &Args{}, WithTemporalThreadModifier(ctx))
				if runErr != nil {
					return "", runErr
				}
				return handle.Value().(string), nil
			})
			err = env.GetWorkflowError()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got error %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got string
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// runFunctionScript runs body as the main function of a script, in a workflow that logs to the
// returned buffer.
func runFunctionScript(t *testing.T, body string, modifiers ...ThreadModifier) (*bytes.Buffer, error) {
	t.Helper()
	rt := NewRuntimeWithModules(slogt.New(t), NewModules(WithModule("m", functionModule{})))
	session, err := rt.LoadScript(&Script{Name: "main.star", Contents: "def main():\n    " + body + "\n"})
	if err != nil {
		t.Fatal(err)
	}
	main, err := session.GetGlobal("main")
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	env := suite.NewTestWorkflowEnvironment()
	var runErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, runErr = session.Execute(main, &Args{}, append(modifiers, WithTemporalThreadModifier(ctx))...)
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	return &logs, runErr
}

// The Go stack differs from one replay to the next, so a script must not see it.
func TestPanicInCoroutineLogsItsStack(t *testing.T) {
	logs, err := runFunctionScript(t, `m.both({"a": lambda: m.boom()})`)
	if !errors.Is(err, errModuleBug) || !strings.Contains(err.Error(), "panic in function lambda: module bug") {
		t.Errorf("got error %v, want the panic", err)
	}
	const frame = "script_function_test.go"
	if err != nil && strings.Contains(err.Error(), frame) {
		t.Errorf("the error shows the Go stack: %v", err)
	}
	if got := logs.String(); !strings.Contains(got, "function=lambda") || !strings.Contains(got, frame) {
		t.Errorf("logs = %q, want the function and the Go stack", got)
	}
}

func TestFunctionInCoroutineRunsUnderTheHooks(t *testing.T) {
	var called, returned []string
	_, err := runFunctionScript(t, `m.both({"a": lambda: m.pause()})`,
		WithFunctionHooks(func(name string, _ *starlark.Thread, _ starlark.Tuple, _ []starlark.Tuple, _ string) error {
			called = append(called, name)
			return nil
		}),
		WithFunctionReturnHooks(func(name string, _ *starlark.Thread, _ starlark.Value, _ error) {
			returned = append(returned, name)
		}))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"main", "m.both", "lambda", "m.pause"}; !slices.Equal(called, want) {
		t.Errorf("called = %q, want %q", called, want)
	}
	if want := []string{"m.pause", "lambda", "m.both", "main"}; !slices.Equal(returned, want) {
		t.Errorf("returned = %q, want %q", returned, want)
	}
}

// A module can call a function after the command that passed it. Nobody reads that command's
// output any more.
func TestREPLFunctionPrintsAfterItsCommand(t *testing.T) {
	rt := NewRuntimeWithModules(slogt.New(t), NewModules(WithModule("m", functionModule{})))
	var logs bytes.Buffer
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, output, err := NewREPLSession(rt, nil, WithTemporalThreadModifier(ctx)).Execute(
			"def report():\n    print('captured=%s' % m.captured())\nreport()\nm.later(report)\n")
		if want := "captured=True\n"; output != want {
			t.Errorf("command output = %q, want %q", output, want)
		}
		return errors.Join(err, workflow.Sleep(ctx, time.Second))
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if want := `msg="captured=False" session=repl`; !strings.Contains(logs.String(), want) {
		t.Errorf("logs = %q, want %q", logs.String(), want)
	}
}

type takesFunction struct {
	fn       any
	defaults any
}

func (takesFunction) Doc() string           { return "Takes a function." }
func (takesFunction) StarTypes() []StarType { return nil }
func (m takesFunction) Bindings() StarDict {
	return StarDict{"take": MakeStarFn("Take a function.", []Param{{Name: "fn", Doc: "The function.", Optional: m.defaults != nil, Default: m.defaults}}, nil, m.fn)}
}

func TestScriptFunctionParamTypes(t *testing.T) {
	const (
		wantContext = "must take workflow.Context first, and a fixed number of arguments"
		wantError   = "must return an error, or one result and an error"
	)
	tests := map[string]struct {
		fn   any
		want string
	}{
		"no arguments":       {func(func() error) error { return nil }, wantContext},
		"no context":         {func(func(string) error) error { return nil }, wantContext},
		"variadic":           {func(func(workflow.Context, ...string) error) error { return nil }, wantContext},
		"no result":          {func(func(workflow.Context)) error { return nil }, wantError},
		"no error":           {func(func(workflow.Context) bool) error { return nil }, wantError},
		"two results":        {func(func(workflow.Context) (bool, any, error)) error { return nil }, wantError},
		"int result":         {func(func(workflow.Context) (int, error)) error { return nil }, "must return bool or any, not int"},
		"in a FuncOrValue":   {func(FuncOrValue[func() error]) error { return nil }, wantContext},
		"in a Dict":          {func(Dict[string, func(workflow.Context) bool]) error { return nil }, wantError},
		"in both":            {func(Dict[FuncOrValue[func() error], string]) error { return nil }, wantContext},
		"without a function": {func(FuncOrValue[string]) error { return nil }, "FuncOrValue needs a function type, not string"},
		"unknown argument":   {func(func(workflow.Context, string, chan int) error) error { return nil }, "argument 2: unknown type: chan int"},
		"unknown value":      {func(Dict[string, chan int]) error { return nil }, "unknown type: chan int"},
		"list of functions":  {func(Dict[string, []func(workflow.Context) error]) error { return nil }, "unknown or unregistered type: func(workflowcontext.Context) error"},
		"only an error":      {func(func(workflow.Context) error) error { return nil }, ""},
		"any result":         {func(Dict[string, FuncOrValue[func(workflow.Context, int) (any, error)]]) error { return nil }, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := NewRuntime(slogt.New(t)).LoadModules(NewModules(WithModule("m", takesFunction{fn: tt.fn})))
			if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("LoadModules() = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestScriptFunctionDefault(t *testing.T) {
	type function = func(workflow.Context) error
	err := NewRuntime(slogt.New(t)).LoadModules(NewModules(WithModule("m", takesFunction{
		fn:       func(function) error { return nil },
		defaults: function(func(workflow.Context) error { return nil }),
	})))
	if want := "function param fn can only default to nil"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("LoadModules() = %v, want %q", err, want)
	}

	for name, module := range map[string]takesFunction{
		"function":          {fn: func(function) error { return nil }, defaults: function(nil)},
		"starlark function": {fn: func(*starlark.Function) error { return nil }, defaults: (*starlark.Function)(nil)},
		"function or value": {fn: func(FuncOrValue[function]) error { return nil }, defaults: FuncOrValue[function]{}},
	} {
		rt := NewRuntimeWithModules(slogt.New(t), NewModules(WithModule("m", module)))
		if help, want := generateHelp(t, rt, "m.take"), "m.take(fn=None)"; !strings.Contains(help, want) {
			t.Errorf("%s: help = %q, want %q", name, help, want)
		}
	}
}

func generateHelp(t *testing.T, rt *Runtime, name string) string {
	t.Helper()
	repl := NewREPLSession(rt, nil)
	if err := repl.initialize(); err != nil {
		t.Fatal(err)
	}
	_, help, err := repl.Execute("help(" + name + ")")
	if err != nil {
		t.Fatal(err)
	}
	return help
}

func TestScriptFunctionBelongsToOneWorkflowRun(t *testing.T) {
	var kept func(workflow.Context) (any, error)
	module := ModuleFunc("Keeps a function.", func(*Session, *slog.Logger) StarDict {
		return StarDict{"keep": MakeStarFn("Keep a function.", []Param{{Name: "fn", Doc: "The function."}}, nil,
			func(_ workflow.Context, fn func(workflow.Context) (any, error)) error {
				kept = fn
				return nil
			})}
	})
	rt := NewRuntimeWithModules(slogt.New(t), NewModules(WithModule("m", module)))
	session, err := rt.LoadScript(&Script{Name: "main.star", Contents: "def answer():\n    return 42\ndef main():\n    m.keep(answer)\n"})
	if err != nil {
		t.Fatal(err)
	}
	main, err := session.GetGlobal("main")
	if err != nil {
		t.Fatal(err)
	}
	const want = "function answer can only be called in the workflow run that passed it"
	run := func(id string, fn func(workflow.Context) error) {
		t.Helper()
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: id})
		env.ExecuteWorkflow(fn)
		if err := env.GetWorkflowError(); err != nil {
			t.Fatal(err)
		}
	}
	run("first", func(ctx workflow.Context) error {
		if _, err := session.Execute(main, &Args{}, WithTemporalThreadModifier(ctx)); err != nil {
			return err
		}
		if got, err := kept(ctx); err != nil || fmt.Sprint(got) != "42" {
			t.Errorf("in its own run: got %v, %v", got, err)
		}
		if _, err := kept(nil); err == nil || err.Error() != want { //nolint:staticcheck // A module's mistake must not panic.
			t.Errorf("without a context: got %v, want %q", err, want)
		}
		return nil
	})
	run("second", func(ctx workflow.Context) error {
		if _, err := kept(ctx); err == nil || err.Error() != want {
			t.Errorf("in another run: got %v, want %q", err, want)
		}
		return nil
	})
}
