// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package starlarkutil

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestExtractFunctions(t *testing.T) {
	tests := []struct {
		name       string
		scriptName string
		contents   string
		wantCount  int
		wantNames  []string
		wantErr    bool
		checkFirst func(*testing.T, *ScriptFunction)
	}{
		{
			name:       "extract single function",
			scriptName: "test.star",
			contents: `
def hello():
    """Says hello"""
    return "Hello, World!"
`,
			wantCount: 1,
			wantNames: []string{"hello"},
			checkFirst: func(t *testing.T, fn *ScriptFunction) {
				if fn.Name != "hello" {
					t.Errorf("name = %v, want hello", fn.Name)
				}
				if fn.Docstring != "Says hello" {
					t.Errorf("docstring = %v, want 'Says hello'", fn.Docstring)
				}
				if !strings.Contains(fn.Source, "def hello()") {
					t.Errorf("source should contain function definition")
				}
			},
		},
		{
			name:       "extract multiple functions",
			scriptName: "multi.star",
			contents: `
def func1():
    pass

def func2():
    """Second function"""
    return 2

def func3():
    return 3
`,
			wantCount: 3,
			wantNames: []string{"func1", "func2", "func3"},
		},
		{
			name:       "extract function with docstring",
			scriptName: "doc.star",
			contents: `
def documented():
    """
    This is a multi-line
    docstring
    """
    return "value"
`,
			wantCount: 1,
			wantNames: []string{"documented"},
			checkFirst: func(t *testing.T, fn *ScriptFunction) {
				if !strings.Contains(fn.Docstring, "multi-line") {
					t.Errorf("docstring = %v, should contain 'multi-line'", fn.Docstring)
				}
			},
		},
		{
			name:       "extract complex function",
			scriptName: "complex.star",
			contents: `
def process(data, option="default"):
    """Processes data with an option"""
    if option == "special":
        return data * 2
    return data
`,
			wantCount: 1,
			wantNames: []string{"process"},
			checkFirst: func(t *testing.T, fn *ScriptFunction) {
				if !strings.Contains(fn.Source, "if option") {
					t.Error("source should contain function body")
				}
			},
		},
		{
			name:       "script with no functions",
			scriptName: "empty.star",
			contents:   `x = 42`,
			wantCount:  0,
			wantNames:  []string{},
		},
		{
			name:       "script with invalid syntax",
			scriptName: "invalid.star",
			contents:   `def broken(`,
			wantErr:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scriptID := uuid.New()
			functions, err := ExtractFunctions(tt.scriptName, tt.contents, scriptID, "test-hash")

			if (err != nil) != tt.wantErr {
				t.Errorf("ExtractFunctions() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if tt.wantErr {
				return
			}

			if len(functions) != tt.wantCount {
				t.Errorf("extracted %v functions, want %v", len(functions), tt.wantCount)
			}

			// Check function names
			gotNames := make([]string, len(functions))
			for i, fn := range functions {
				gotNames[i] = fn.Name
			}

			for _, wantName := range tt.wantNames {
				found := false
				for _, gotName := range gotNames {
					if gotName == wantName {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("expected function %q not found in %v", wantName, gotNames)
				}
			}

			// Check metadata is set
			if len(functions) > 0 {
				fn := functions[0]
				if fn.ScriptID != scriptID {
					t.Errorf("ScriptID = %v, want %v", fn.ScriptID, scriptID)
				}
				if fn.ScriptName != tt.scriptName {
					t.Errorf("ScriptName = %v, want %v", fn.ScriptName, tt.scriptName)
				}

				if tt.checkFirst != nil {
					tt.checkFirst(t, fn)
				}
			}
		})
	}
}

func TestExtractFunctions_PreservesSource(t *testing.T) {
	contents := `
def test_function(x, y):
    """Test docstring"""
    result = x + y
    return result
`

	functions, err := ExtractFunctions("source.star", contents, uuid.New(), "test-hash")
	if err != nil {
		t.Fatalf("ExtractFunctions() error = %v", err)
	}

	if len(functions) != 1 {
		t.Fatalf("expected 1 function, got %v", len(functions))
	}

	fn := functions[0]

	// Source should contain the full function definition
	if !strings.Contains(fn.Source, "def test_function") {
		t.Error("source missing function definition")
	}
	if !strings.Contains(fn.Source, "result = x + y") {
		t.Error("source missing function body")
	}
	if !strings.Contains(fn.Source, "return result") {
		t.Error("source missing return statement")
	}
}

func TestExtractFunctions_MultipleFunctionsIsolation(t *testing.T) {
	contents := `
def first():
    return 1

def second():
    return 2
`

	functions, err := ExtractFunctions("isolation.star", contents, uuid.New(), "test-hash")
	if err != nil {
		t.Fatalf("ExtractFunctions() error = %v", err)
	}

	if len(functions) != 2 {
		t.Fatalf("expected 2 functions, got %v", len(functions))
	}

	// Each function source should not contain the other function
	for i, fn := range functions {
		if fn.Name == "first" {
			if strings.Contains(fn.Source, "def second") {
				t.Error("first() source should not contain second() definition")
			}
		}
		if fn.Name == "second" {
			if strings.Contains(fn.Source, "def first") {
				t.Error("second() source should not contain first() definition")
			}
		}

		// But should contain its own definition
		if !strings.Contains(fn.Source, "def "+fn.Name) {
			t.Errorf("function[%d] source missing its own definition", i)
		}
	}
}

func TestResolveBoundFunctionSources_LastWriteWins(t *testing.T) {
	src := `
load("b.star", "help")
load("c.star", "help")

def help():
	"""local"""
	return "local"
`

	resolve := func(module, from string) (string, bool) {
		if module == "b.star" && from == "help" {
			return "def help():\n\t\"\"\"b\"\"\"\n\treturn \"b\"\n", true
		}
		if module == "c.star" && from == "help" {
			return "def help():\n\t\"\"\"c\"\"\"\n\treturn \"c\"\n", true
		}
		return "", false
	}

	wanted := map[string]struct{}{"help": {}}
	bound, err := ResolveBoundFunctionSources("root.star", src, wanted, resolve)
	if err != nil {
		t.Fatalf("ResolveBoundFunctionSources error: %v", err)
	}
	if got := strings.TrimSpace(bound["help"]); !strings.Contains(got, `"""local"""`) {
		t.Fatalf("expected local def to win, got: %q", got)
	}
}
