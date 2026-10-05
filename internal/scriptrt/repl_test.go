// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"log/slog"
	"strings"
	"testing"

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
