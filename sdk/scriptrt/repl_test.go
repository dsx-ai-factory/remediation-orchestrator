// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"runtime"
	"strings"
	"testing"
	"weak"

	"github.com/neilotoole/slogt"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// setupREPLTest is a helper to initialize a REPLSession for testing.
func setupREPLTest(t *testing.T) *REPLSession {
	rt := NewRuntime(slog.Default()) // Use a default logger for tests.
	rt.LoadModules(&Modules{})       // make sure modules are loaded
	repl := NewREPLSession(rt, nil)
	if err := repl.initialize(); err != nil {
		t.Fatalf("failed to initialize REPL session: %v", err)
	}
	return repl
}

func TestREPLSession_Execute(t *testing.T) {
	tests := []struct {
		name        string
		code        string
		wantOutput  string
		wantResult  starlark.Value
		expectedErr string
	}{
		{
			name:       "simple expression",
			code:       "1 + 1",
			wantOutput: "2",
			wantResult: starlark.MakeInt(2),
		},
		{
			name:       "print statement",
			code:       "print('hello')",
			wantOutput: "hello\n",
			wantResult: starlark.None,
		},
		{
			name:        "syntax error",
			code:        "1 +",
			expectedErr: "error parsing code",
		},
		{
			name:        "evaluation error",
			code:        "1 / 0",
			expectedErr: "error evaluating code",
		},
		{
			name: "multiple statements",
			code: `
x = 10
y = 20
print(x + y)
`,
			wantOutput: "30\n",
			wantResult: starlark.None, // Last statement is print, so result is None
		},
		{
			name:       "print with kwargs",
			code:       "print(1,2,3,a=4,b=5)",
			wantOutput: "1 2 3 \"a\"=4 \"b\"=5\n",
			wantResult: starlark.None,
		},
		{
			name:       "print no args",
			code:       "print()",
			wantOutput: "\n",
			wantResult: starlark.None,
		},
		{
			name:       "assignment",
			code:       "x = 1",
			wantOutput: "",
			wantResult: starlark.None,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repl := setupREPLTest(t)
			gotResult, gotOutput, err := repl.Execute(tt.code)

			if tt.expectedErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.expectedErr)
				}
				if !strings.Contains(err.Error(), tt.expectedErr) {
					t.Fatalf("expected error containing %q, got %q", tt.expectedErr, err)
				}
				return // Stop here if we expected an error
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if gotOutput != tt.wantOutput {
				t.Errorf("Execute() gotOutput = %q, want %q", gotOutput, tt.wantOutput)
			}

			if tt.wantResult == nil {
				return
			}

			if gotResult == nil {
				return
			}

			if gotResult.String() != tt.wantResult.String() {
				t.Errorf("Execute() gotResult = %v, want %v", gotResult, tt.wantResult)
			}
		})
	}
}

func TestREPLSession_GetCompletions(t *testing.T) {
	repl := setupREPLTest(t)

	completions, err := repl.GetCompletions()
	if err != nil {
		t.Fatalf("GetCompletions() failed: %v", err)
	}

	if completions == "" {
		t.Error("GetCompletions() returned empty string")
	}

	// Should be valid JSON
	if !strings.HasPrefix(completions, "[") || !strings.HasSuffix(completions, "]") {
		t.Errorf("GetCompletions() should return JSON array, got: %s", completions[:min(100, len(completions))])
	}
}

func TestREPLSession_GetCompletions_IncludesHelp(t *testing.T) {
	repl := setupREPLTest(t)

	completions, err := repl.GetCompletions()
	if err != nil {
		t.Fatalf("GetCompletions() failed: %v", err)
	}

	if !strings.Contains(completions, `"name": "help"`) {
		t.Error("GetCompletions() should include help function in completions")
	}
}

func TestREPLSession_GetCompletions_OmitsModuleMembers(t *testing.T) {
	repl := setupREPLTest(t)

	completions, err := repl.GetCompletions()
	if err != nil {
		t.Fatalf("GetCompletions() failed: %v", err)
	}

	var docs []StarModuleDoc
	if err = json.Unmarshal([]byte(completions), &docs); err != nil {
		t.Fatalf("GetCompletions() returned invalid JSON: %v", err)
	}

	var moduleName string
	for _, doc := range docs {
		if doc.Name == "" {
			if len(doc.Functions) == 0 {
				t.Error("builtins should keep their functions in the index")
			}
			continue
		}
		if len(doc.Functions) != 0 || len(doc.Types) != 0 || len(doc.Constants) != 0 {
			t.Errorf("module %q should not carry members in the index", doc.Name)
		}
		moduleName = doc.Name
	}
	if moduleName == "" {
		t.Skip("test runtime has no named modules")
	}

	moduleDoc, err := repl.GetModuleCompletions(moduleName, 0)
	if err != nil {
		t.Fatalf("GetModuleCompletions(%q) failed: %v", moduleName, err)
	}
	var doc StarModuleDoc
	if err = json.Unmarshal([]byte(moduleDoc), &doc); err != nil {
		t.Fatalf("GetModuleCompletions() returned invalid JSON: %v", err)
	}
	if doc.Name != moduleName {
		t.Errorf("got module %q, want %q", doc.Name, moduleName)
	}

	if _, err := repl.GetModuleCompletions("no_such_module", 0); err == nil {
		t.Error("GetModuleCompletions() should fail for an unknown module")
	}
}

func TestJSONModuleDocPageGenerator_PagesCoverModule(t *testing.T) {
	repl := setupREPLTest(t)
	if _, err := repl.GetCompletions(); err != nil {
		t.Fatalf("GetCompletions() failed: %v", err)
	}
	modules := repl.rt.StarModules()

	readPage := func(moduleName string, cursor, maxBytes int) StarModuleDocPage {
		t.Helper()
		raw, err := JSONModuleDocPageGenerator(moduleName, cursor, maxBytes)(repl.rt, modules)
		if err != nil {
			t.Fatalf("page for %q at cursor %d failed: %v", moduleName, cursor, err)
		}
		var page StarModuleDocPage
		if err = json.Unmarshal([]byte(raw), &page); err != nil {
			t.Fatalf("invalid page JSON: %v", err)
		}
		return page
	}

	checked := 0
	for name := range modules {
		whole := readPage(name, 0, 1<<30)
		if whole.NextCursor != nil {
			t.Fatalf("module %q: unbounded page should not have a next cursor", name)
		}
		want := len(whole.Constants) + len(whole.Functions) + len(whole.Types)
		if want < 2 {
			continue
		}

		// A one-byte budget forces a single item per page.
		got, cursor := 0, 0
		for pages := 0; ; pages++ {
			if pages > want {
				t.Fatalf("module %q: paging did not terminate", name)
			}
			page := readPage(name, cursor, 1)
			got += len(page.Constants) + len(page.Functions) + len(page.Types)
			if page.NextCursor == nil {
				break
			}
			cursor = *page.NextCursor
		}
		if got != want {
			t.Errorf("module %q: pages returned %d items, want %d", name, got, want)
		}
		checked++
	}
	if checked == 0 {
		t.Skip("test runtime has no module with multiple items")
	}

	if _, err := JSONModuleDocPageGenerator("", 1<<20, 1)(repl.rt, modules); err == nil {
		t.Error("expected an out-of-range cursor to fail")
	}
}

func TestREPLSession_GetSessionVariables_Empty(t *testing.T) {
	repl := setupREPLTest(t)

	variables, err := repl.GetSessionVariables()
	if err != nil {
		t.Fatalf("GetSessionVariables() failed: %v", err)
	}

	if variables != "{}" {
		t.Errorf("GetSessionVariables() should return empty object for new session, got: %s", variables)
	}
}

func TestREPLSession_GetSessionVariables_WithUserVariables(t *testing.T) {
	repl := setupREPLTest(t)

	// Execute some code to create user variables
	_, _, err := repl.Execute("foo = 'bar'")
	if err != nil {
		t.Fatalf("Failed to execute code: %v", err)
	}

	_, _, err = repl.Execute("num = 42")
	if err != nil {
		t.Fatalf("Failed to execute code: %v", err)
	}

	variables, err := repl.GetSessionVariables()
	if err != nil {
		t.Fatalf("GetSessionVariables() failed: %v", err)
	}

	// Should contain our user variables
	if !strings.Contains(variables, "foo") {
		t.Errorf("GetSessionVariables() should contain 'foo', got: %s", variables)
	}

	if !strings.Contains(variables, "num") {
		t.Errorf("GetSessionVariables() should contain 'num', got: %s", variables)
	}

	// Should not contain built-ins like 'print'
	if strings.Contains(variables, "print") {
		t.Errorf("GetSessionVariables() should not contain built-ins like 'print', got: %s", variables)
	}
}

func TestREPLSession_GetSessionVariables_FilterBuiltins(t *testing.T) {
	repl := setupREPLTest(t)

	// Execute code that uses built-ins but doesn't create new ones
	_, _, err := repl.Execute("print('hello')")
	if err != nil {
		t.Fatalf("Failed to execute code: %v", err)
	}

	variables, err := repl.GetSessionVariables()
	if err != nil {
		t.Fatalf("GetSessionVariables() failed: %v", err)
	}

	// Should still be empty since we didn't create user variables
	if variables != "{}" {
		t.Errorf("GetSessionVariables() should return empty object when only using built-ins, got: %s", variables)
	}
}

func TestREPLSession_LoaderRejectsSetupPhaseCalls(t *testing.T) {
	for _, tc := range []struct {
		name       string
		sessionMod bool
		perCallMod bool
	}{
		{name: "session modifier", sessionMod: true},
		{name: "per-call modifier", perCallMod: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			source := func(_ context.Context, scriptName string) (*Script, error) {
				reads++
				if scriptName != "shared.star" {
					return nil, errors.New("unexpected script")
				}
				return &Script{Name: "shared.star", Contents: "VALUE = 7\n"}, nil
			}

			var setupErr error
			preload := func(thread *starlark.Thread) {
				_, setupErr = thread.Load(thread, "shared.star")
			}

			rt := NewRuntime(slogt.New(t))
			var sessionMods []ThreadModifier
			var execOpts []REPLExecuteOption
			if tc.sessionMod {
				sessionMods = append(sessionMods, preload)
			}
			if tc.perCallMod {
				execOpts = append(execOpts, WithREPLThreadModifiers(preload))
			}

			repl := NewREPLSession(rt, source, sessionMods...)
			val, _, err := repl.Execute(`load("shared.star", "VALUE"); VALUE + 1`, execOpts...)
			if err != nil {
				t.Fatalf("Execute failed: %v", err)
			}
			if !errors.Is(setupErr, errREPLLoaderDuringSetup) {
				t.Fatalf("setup thread.Load error = %v, want %v", setupErr, errREPLLoaderDuringSetup)
			}
			if reads != 1 {
				t.Fatalf("source reads = %d, want 1 (only from post-setup evaluation)", reads)
			}
			if val != nil && val != starlark.None {
				t.Fatalf("unexpected non-None multi-statement result: %v", val)
			}
			res, _, err := repl.Execute("VALUE")
			if err != nil {
				t.Fatalf("second Execute failed: %v", err)
			}
			if res.String() != "7" {
				t.Fatalf("VALUE = %v, want 7", res)
			}
		})
	}
}

func TestREPLSession_ImportDoesNotLeakCommandLogger(t *testing.T) {
	var runtimeOut bytes.Buffer
	rt := NewRuntimeWithModules(slog.New(slog.NewJSONHandler(&runtimeOut, nil)), NewModules(
		WithBuiltin(ModuleFunc("REPL logging probe.", func(_ *Session, ctorLogger *slog.Logger) StarDict {
			return StarDict{
				"log_call": MakeStarFn("Log via invocation logger.", []Param{{Name: "msg", Doc: "Message."}}, nil,
					func(logger *slog.Logger, msg string) error {
						logger.Info(msg)
						return nil
					}),
				"log_ctor": MakeStarFn("Log via constructor logger.", []Param{{Name: "msg", Doc: "Message."}}, nil,
					func(msg string) error {
						ctorLogger.Info(msg)
						return nil
					}),
			}
		})),
	))

	scripts := map[string]*Script{
		"leaf.star": {Name: "leaf.star", Contents: `
log_call("leaf import")
def report():
    log_call("command call")
    log_ctor("legacy ctor")
`},
		"mid.star": {Name: "mid.star", Contents: `
load("leaf.star", _report="report")
log_call("mid import")
report = _report
`},
	}
	repl := NewREPLSession(rt, func(_ context.Context, scriptName string) (*Script, error) {
		if sc, ok := scripts[scriptName]; ok {
			return sc, nil
		}
		return nil, errors.New("not found")
	})

	// Command A imports mid.star -> leaf.star under workflow logger A.
	var cmdABufRef weak.Pointer[bytes.Buffer]
	var cmdAOut string
	func() {
		cmdABuf := &bytes.Buffer{}
		cmdABufRef = weak.Make(cmdABuf)
		var suiteA testsuite.WorkflowTestSuite
		suiteA.SetLogger(temporallog.NewStructuredLogger(slog.New(slog.NewJSONHandler(cmdABuf, nil))))
		envA := suiteA.NewTestWorkflowEnvironment()
		envA.ExecuteWorkflow(func(ctx workflow.Context) error {
			_, _, err := repl.Execute(`load("mid.star", "report")`, WithREPLThreadModifiers(WithTemporalThreadModifier(ctx)))
			return err
		})
		if err := envA.GetWorkflowError(); err != nil {
			t.Fatalf("command A failed: %v", err)
		}
		cmdAOut = cmdABuf.String()
	}()

	// Verify nested REPL imports went to command A with one loaded_script attribute each.
	for _, want := range []struct {
		msg          string
		loadedScript string
	}{
		{msg: "leaf import", loadedScript: "leaf.star"},
		{msg: "mid import", loadedScript: "mid.star"},
	} {
		found := false
		for line := range strings.SplitSeq(strings.TrimSpace(cmdAOut), "\n") {
			if !strings.Contains(line, `"`+want.msg+`"`) {
				continue
			}
			found = true
			if got := strings.Count(line, `"loaded_script"`); got != 1 {
				t.Errorf("%q line has %d loaded_script attributes: %s", want.msg, got, line)
			}
			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatal(err)
			}
			if record["session"] != "repl" || record["loaded_script"] != want.loadedScript {
				t.Errorf("%q record = %v, want session=repl loaded_script=%q", want.msg, record, want.loadedScript)
			}
		}
		if !found {
			t.Errorf("missing %q in command A output: %s", want.msg, cmdAOut)
		}
	}

	// Command A's logger buffer must not be retained by REPL globals or depScriptLoader.cache.
	for range 3 {
		runtime.GC()
	}
	if cmdABufRef.Value() != nil {
		t.Errorf("command A logger buffer was retained after command A finished")
	}

	// Command B calls the imported report() under workflow logger B.
	var cmdBOut bytes.Buffer
	var suiteB testsuite.WorkflowTestSuite
	suiteB.SetLogger(temporallog.NewStructuredLogger(slog.New(slog.NewJSONHandler(&cmdBOut, nil))))
	envB := suiteB.NewTestWorkflowEnvironment()
	envB.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, _, err := repl.Execute(`report()`, WithREPLThreadModifiers(WithTemporalThreadModifier(ctx)))
		return err
	})
	if err := envB.GetWorkflowError(); err != nil {
		t.Fatalf("command B failed: %v", err)
	}

	if !strings.Contains(cmdBOut.String(), `"msg":"command call"`) {
		t.Errorf("command B missed invocation log: %s", &cmdBOut)
	}
	if strings.Contains(cmdBOut.String(), `"legacy ctor"`) {
		t.Errorf("unexpected legacy ctor log on command B: %s", &cmdBOut)
	}
	if !strings.Contains(runtimeOut.String(), `"msg":"legacy ctor"`) {
		t.Errorf("legacy constructor log should stay on runtime logger, got: %s", &runtimeOut)
	}
}
