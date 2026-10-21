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
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

func TestValidateSingleExpression(t *testing.T) {
	tests := []struct {
		name        string
		source      string
		expectError bool
		description string
	}{
		{
			name:        "valid single expression",
			source:      "my_function(arg1, arg2)",
			expectError: false,
			description: "Simple function call should be valid",
		},
		{
			name:        "valid complex expression",
			source:      "module.function(param('test', 'key'), 42 + 10)",
			expectError: false,
			description: "Complex expression with nested calls should be valid",
		},
		{
			name:        "multiple statements",
			source:      "x = 1\ny = 2",
			expectError: true,
			description: "Multiple statements should be rejected",
		},
		{
			name:        "empty source",
			source:      "",
			expectError: true,
			description: "Empty source should be rejected",
		},
		{
			name:        "assignment statement",
			source:      "x = 42",
			expectError: true,
			description: "Assignment statement should be rejected",
		},
		{
			name:        "function definition",
			source:      "def func(): pass",
			expectError: true,
			description: "Function definition should be rejected",
		},
		{
			name:        "load statement",
			source:      "load('module', 'func')",
			expectError: true,
			description: "Load statement should be rejected",
		},
		{
			name:        "if statement",
			source:      "if True: pass",
			expectError: true,
			description: "If statement should be rejected",
		},
		{
			name:        "for loop",
			source:      "for x in [1,2,3]: pass",
			expectError: true,
			description: "For loop should be rejected",
		},
		{
			name:        "valid literal",
			source:      "42",
			expectError: false,
			description: "Simple literal should be valid",
		},
		{
			name:        "valid list",
			source:      "[1, 2, 3]",
			expectError: false,
			description: "List literal should be valid",
		},
		{
			name:        "valid dict",
			source:      "{'key': 'value'}",
			expectError: false,
			description: "Dict literal should be valid",
		},
		{
			name:        "valid binary expression",
			source:      "a + b * c",
			expectError: false,
			description: "Binary expression should be valid",
		},
		{
			name:        "valid conditional expression",
			source:      "a if b else c",
			expectError: false,
			description: "Conditional expression should be valid",
		},
		{
			name:        "valid comprehension",
			source:      "[x for x in range(10) if x > 5]",
			expectError: false,
			description: "List comprehension should be valid",
		},
		{
			name:        "valid slice expression",
			source:      "arr[1:10:2]",
			expectError: false,
			description: "Slice expression should be valid",
		},
		{
			name:        "valid index expression",
			source:      "arr[0]",
			expectError: false,
			description: "Index expression should be valid",
		},
		{
			name:        "valid dot expression",
			source:      "obj.attr",
			expectError: false,
			description: "Dot expression should be valid",
		},
		{
			name:        "valid unary expression",
			source:      "-x",
			expectError: false,
			description: "Unary expression should be valid",
		},
		{
			name:        "valid parentheses",
			source:      "(a + b) * c",
			expectError: false,
			description: "Parenthesized expression should be valid",
		},
		{
			name:        "syntax error",
			source:      "my_function(arg1, arg2", // Missing closing paren
			expectError: true,
			description: "Syntax error should be rejected",
		},
		{
			name:        "whitespace only",
			source:      "   \n  \t  ",
			expectError: true,
			description: "Whitespace only should be rejected",
		},
		{
			name:        "comment only",
			source:      "# This is a comment",
			expectError: true,
			description: "Comment only should be rejected",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expr, err := ValidateSingleExpression(tt.source)
			if tt.expectError {
				if err == nil {
					t.Errorf("ValidateSingleExpression() expected error but got none for: %s", tt.description)
				}
			} else {
				if err != nil {
					t.Errorf("ValidateSingleExpression() unexpected error: %v for: %s", err, tt.description)
				}
				if expr == nil {
					t.Errorf("ValidateSingleExpression() returned nil expression for: %s", tt.description)
				}
			}
		})
	}
}

func TestValidateFunctionCall(t *testing.T) {
	// First, create valid expressions
	validExpr, _ := ValidateSingleExpression("my_function(arg1, arg2)")
	invalidExpr, _ := ValidateSingleExpression("42")

	tests := []struct {
		name         string
		expr         syntax.Expr
		expectedArgs int
		expectError  bool
		description  string
	}{
		{
			name:         "valid function call with correct args",
			expr:         validExpr,
			expectedArgs: 2,
			expectError:  false,
			description:  "Function call with correct number of arguments should be valid",
		},
		{
			name:         "valid function call with wrong args",
			expr:         validExpr,
			expectedArgs: 3,
			expectError:  true,
			description:  "Function call with wrong number of arguments should be rejected",
		},
		{
			name:         "valid function call with any args",
			expr:         validExpr,
			expectedArgs: -1,
			expectError:  false,
			description:  "Function call with any number of arguments should be valid",
		},
		{
			name:         "invalid expression type",
			expr:         invalidExpr,
			expectedArgs: 2,
			expectError:  true,
			description:  "Non-function call expression should be rejected",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			call, err := ValidateFunctionCall(tt.expr, tt.expectedArgs)
			if tt.expectError {
				if err == nil {
					t.Errorf("ValidateFunctionCall() expected error but got none for: %s", tt.description)
				}
			} else {
				if err != nil {
					t.Errorf("ValidateFunctionCall() unexpected error: %v for: %s", err, tt.description)
				}
				if call == nil {
					t.Errorf("ValidateFunctionCall() returned nil call for: %s", tt.description)
				}
			}
		})
	}
}

func TestExtractFunctionName(t *testing.T) {
	tests := []struct {
		name           string
		source         string
		expectedFnName string
		expectedModule string
		description    string
	}{
		{
			name:           "simple function call",
			source:         "my_function()",
			expectedFnName: "my_function",
			expectedModule: "",
			description:    "Simple function call should extract function name only",
		},
		{
			name:           "module function call",
			source:         "module.my_function()",
			expectedFnName: "my_function",
			expectedModule: "module",
			description:    "Module function call should extract both module and function name",
		},
		{
			name:           "nested module function call",
			source:         "module.submodule.function()",
			expectedFnName: "",
			expectedModule: "",
			description:    "Nested module function call should not be supported",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expr, err := ValidateSingleExpression(tt.source)
			if err != nil {
				t.Fatalf("Failed to parse expression: %v", err)
			}

			call, err := ValidateFunctionCall(expr, -1)
			if err != nil {
				t.Fatalf("Failed to validate function call: %v", err)
			}

			fnName, moduleName := ExtractFunctionName(call)
			if fnName != tt.expectedFnName {
				t.Errorf("ExtractFunctionName() fnName = %v, want %v for: %s", fnName, tt.expectedFnName, tt.description)
			}
			if moduleName != tt.expectedModule {
				t.Errorf("ExtractFunctionName() moduleName = %v, want %v for: %s", moduleName, tt.expectedModule, tt.description)
			}
		})
	}
}

func TestCountFunctionCalls(t *testing.T) {
	tests := []struct {
		name          string
		source        string
		functionNames []string
		expectedCount int
		description   string
	}{
		{
			name:          "no matching functions",
			source:        "other_function()",
			functionNames: []string{"target_func"},
			expectedCount: 0,
			description:   "Should return 0 when no target functions are called",
		},
		{
			name:          "single matching function",
			source:        "target_func()",
			functionNames: []string{"target_func"},
			expectedCount: 1,
			description:   "Should return 1 for single target function call",
		},
		{
			name:          "multiple matching functions",
			source:        "target_func() + target_func()",
			functionNames: []string{"target_func"},
			expectedCount: 2,
			description:   "Should return 2 for multiple target function calls",
		},
		{
			name:          "nested function calls",
			source:        "outer(target_func(inner()))",
			functionNames: []string{"target_func"},
			expectedCount: 1,
			description:   "Should count function calls in nested expressions",
		},
		{
			name:          "function calls in lists",
			source:        "[target_func(), other(), target_func()]",
			functionNames: []string{"target_func"},
			expectedCount: 2,
			description:   "Should count function calls in list literals",
		},
		{
			name:          "function calls in dicts",
			source:        "{'key': target_func(), 'value': other()}",
			functionNames: []string{"target_func"},
			expectedCount: 1,
			description:   "Should count function calls in dict literals",
		},
		{
			name:          "function calls in comprehensions",
			source:        "[target_func(x) for x in range(10) if target_func(x) > 5]",
			functionNames: []string{"target_func"},
			expectedCount: 2,
			description:   "Should count function calls in comprehensions",
		},
		{
			name:          "module function calls",
			source:        "module.target_func()",
			functionNames: []string{"target_func"},
			expectedCount: 1,
			description:   "Should count module function calls",
		},
		{
			name:          "multiple target functions",
			source:        "func1() + func2() + func1()",
			functionNames: []string{"func1", "func2"},
			expectedCount: 3,
			description:   "Should count multiple different target functions",
		},
		{
			name:          "complex nested expression",
			source:        "func1(func2(x), [func1(y) for y in z if func2(y)])",
			functionNames: []string{"func1", "func2"},
			expectedCount: 4,
			description:   "Should count all function calls in complex nested expressions",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expr, err := ValidateSingleExpression(tt.source)
			if err != nil {
				t.Fatalf("Failed to parse expression: %v", err)
			}

			count := CountFunctionCalls(expr, tt.functionNames)
			if count != tt.expectedCount {
				t.Errorf("CountFunctionCalls() = %v, want %v for: %s", count, tt.expectedCount, tt.description)
			}
		})
	}
}

func TestCountAllFunctionCalls(t *testing.T) {
	tests := []struct {
		name          string
		source        string
		expectedCount int
		description   string
	}{
		{
			name:          "no function calls",
			source:        "'hello' + 'world'",
			expectedCount: 0,
			description:   "Should count 0 for expressions without function calls",
		},
		{
			name:          "single function call",
			source:        "func()",
			expectedCount: 1,
			description:   "Should count single function call",
		},
		{
			name:          "nested function calls",
			source:        "func1(func2(), func3())",
			expectedCount: 3,
			description:   "Should count all nested function calls",
		},
		{
			name:          "function calls in list",
			source:        "[func1(), func2(), func3()]",
			expectedCount: 3,
			description:   "Should count function calls in list",
		},
		{
			name:          "function calls in dict",
			source:        "{'key1': func1(), 'key2': func2()}",
			expectedCount: 2,
			description:   "Should count function calls in dict values",
		},
		{
			name:          "function calls in conditional",
			source:        "func1() if condition() else func2()",
			expectedCount: 3,
			description:   "Should count all function calls in conditional expression",
		},
		{
			name:          "builtin functions",
			source:        "str(123) + len([1,2,3])",
			expectedCount: 2,
			description:   "Should count builtin function calls",
		},
		{
			name:          "method calls",
			source:        "obj.method1() + obj.method2()",
			expectedCount: 2,
			description:   "Should count method calls",
		},
		{
			name:          "choose with function arguments",
			source:        "choose(func(), 'description')",
			expectedCount: 2, // choose itself + func()
			description:   "Should count both choose and function in its arguments",
		},
		{
			name:          "choose with literals only",
			source:        "choose('REPAIR', 'description')",
			expectedCount: 1, // Just choose itself
			description:   "Should count only choose call when arguments are literals",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expr, err := ValidateSingleExpression(tt.source)
			if err != nil {
				t.Fatalf("Failed to parse expression: %v", err)
			}

			count := CountAllFunctionCalls(expr)
			if count != tt.expectedCount {
				t.Errorf("CountAllFunctionCalls() = %v, want %v for: %s", count, tt.expectedCount, tt.description)
			}
		})
	}
}

func TestCountFunctionCallsInArguments(t *testing.T) {
	tests := []struct {
		name          string
		source        string
		expectedCount int
		description   string
	}{
		{
			name:          "choose with no function calls",
			source:        "choose('REPAIR', 'hardware failure')",
			expectedCount: 0,
			description:   "Should count 0 when choose has only literal arguments",
		},
		{
			name:          "choose with function call in first arg",
			source:        "choose(get_status(), 'description')",
			expectedCount: 1,
			description:   "Should count function call in first argument",
		},
		{
			name:          "choose with function call in second arg",
			source:        "choose('REPAIR', get_description())",
			expectedCount: 1,
			description:   "Should count function call in second argument",
		},
		{
			name:          "choose with multiple function calls",
			source:        "choose(get_choice(), get_description())",
			expectedCount: 2,
			description:   "Should count all function calls in arguments",
		},
		{
			name:          "choose with nested function calls",
			source:        "choose(process(validate()), format(get_msg()))",
			expectedCount: 4,
			description:   "Should count nested function calls in arguments",
		},
		{
			name:          "choose with conditional containing functions",
			source:        "choose('REPAIR' if check() else 'OK', desc())",
			expectedCount: 2,
			description:   "Should count function calls in conditional expressions",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expr, err := ValidateSingleExpression(tt.source)
			if err != nil {
				t.Fatalf("Failed to parse expression: %v", err)
			}

			// Extract the CallExpr (should be a choose call)
			call, ok := expr.(*syntax.CallExpr)
			if !ok {
				t.Fatalf("Expected CallExpr, got %T", expr)
			}

			count := CountFunctionCallsInArguments(call)
			if count != tt.expectedCount {
				t.Errorf("CountFunctionCallsInArguments() = %v, want %v for: %s", count, tt.expectedCount, tt.description)
			}
		})
	}
}

func TestValidateNoDangerousOperations(t *testing.T) {
	tests := []struct {
		name        string
		source      string
		expectError bool
		description string
	}{
		// Valid expressions - should not error
		{
			name:        "safe function call",
			source:      "safe_function(arg1, arg2)",
			expectError: false,
			description: "Safe function calls should be allowed",
		},
		{
			name:        "arithmetic operations",
			source:      "a + b * c - d / e",
			expectError: false,
			description: "Arithmetic operations should be allowed",
		},
		{
			name:        "list operations",
			source:      "[1, 2, 3] + [4, 5, 6]",
			expectError: false,
			description: "List operations should be allowed",
		},
		{
			name:        "dict operations",
			source:      "{'key': 'value', 'other': 42}",
			expectError: false,
			description: "Dict operations should be allowed",
		},
		{
			name:        "string operations",
			source:      "'hello' + ' ' + 'world'",
			expectError: false,
			description: "String operations should be allowed",
		},
		{
			name:        "conditional expressions",
			source:      "a if b else c",
			expectError: false,
			description: "Conditional expressions should be allowed",
		},
		{
			name:        "comprehensions",
			source:      "[x for x in range(10) if x > 5]",
			expectError: false,
			description: "Comprehensions should be allowed",
		},
		{
			name:        "module function calls",
			source:      "module.safe_function()",
			expectError: false,
			description: "Module function calls should be allowed",
		},
		{
			name:        "attribute access",
			source:      "obj.safe_attr",
			expectError: false,
			description: "Safe attribute access should be allowed",
		},
		{
			name:        "index operations",
			source:      "arr[0]",
			expectError: false,
			description: "Index operations should be allowed",
		},
		{
			name:        "slice operations",
			source:      "arr[1:10:2]",
			expectError: false,
			description: "Slice operations should be allowed",
		},
		{
			name:        "getattr function call",
			source:      "getattr(obj, 'attr')",
			expectError: true,
			description: "getattr() function should be forbidden",
		},
		{
			name:        "dir function call",
			source:      "dir(obj)",
			expectError: true,
			description: "dir() function should be forbidden",
		},
		{
			name:        "nested dangerous function call",
			source:      "safe_func(getattr(obj, 'attr'))",
			expectError: true,
			description: "Nested dangerous function calls should be detected",
		},
		{
			name:        "dangerous function in list",
			source:      "[safe_func(), getattr(obj, 'attr'), other_func()]",
			expectError: true,
			description: "Dangerous function calls in lists should be detected",
		},
		{
			name:        "dangerous function in dict",
			source:      "{'key': safe_func(), 'danger': getattr(obj, 'attr')}",
			expectError: true,
			description: "Dangerous function calls in dicts should be detected",
		},
		{
			name:        "dangerous function in comprehension",
			source:      "[getattr(obj, 'attr') for x in range(10)]",
			expectError: true,
			description: "Dangerous function calls in comprehensions should be detected",
		},
		{
			name:        "dangerous function in conditional",
			source:      "getattr(obj, 'attr') if condition else safe_func()",
			expectError: true,
			description: "Dangerous function calls in conditionals should be detected",
		},
		{
			name:        "dangerous function in binary expression",
			source:      "safe_func() + getattr(obj, 'attr')",
			expectError: true,
			description: "Dangerous function calls in binary expressions should be detected",
		},
		{
			name:        "dangerous function in unary expression",
			source:      "not getattr(obj, 'attr')",
			expectError: true,
			description: "Dangerous function calls in unary expressions should be detected",
		},
		{
			name:        "dangerous function in parentheses",
			source:      "(getattr(obj, 'attr'))",
			expectError: true,
			description: "Dangerous function calls in parentheses should be detected",
		},
		{
			name:        "dangerous function in slice",
			source:      "arr[getattr(obj, 'attr'):10]",
			expectError: true,
			description: "Dangerous function calls in slices should be detected",
		},
		{
			name:        "dangerous function in index",
			source:      "arr[getattr(obj, 'attr')]",
			expectError: true,
			description: "Dangerous function calls in indices should be detected",
		},
		{
			name:        "multiple dangerous functions",
			source:      "getattr(obj, 'attr1') + dir(obj) + getattr(obj, 'attr2')",
			expectError: true,
			description: "Multiple dangerous function calls should be detected",
		},
		{
			name:        "dangerous function with safe operations",
			source:      "safe_func() + getattr(obj, 'attr') + other_safe_func()",
			expectError: true,
			description: "Mixed safe and dangerous operations should be detected",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expr, err := ValidateSingleExpression(tt.source)
			if err != nil {
				t.Fatalf("Failed to parse expression: %v", err)
			}

			err = ValidateNoDangerousOperations(expr)
			if tt.expectError {
				if err == nil {
					t.Errorf("ValidateNoDangerousOperations() expected error but got none for: %s", tt.description)
				}
			} else {
				if err != nil {
					t.Errorf("ValidateNoDangerousOperations() unexpected error: %v for: %s", err, tt.description)
				}
			}
		})
	}
}

func TestParseFunction(t *testing.T) {
	tests := []struct {
		name           string
		source         string
		expectedName   string
		expectedParams []string
		expectedDoc    string
		expectError    bool
		description    string
	}{
		{
			name:           "simple function",
			source:         "def my_func():\n    return 42",
			expectedName:   "my_func",
			expectedParams: []string{},
			expectedDoc:    "",
			expectError:    false,
			description:    "Simple function without parameters should be parsed",
		},
		{
			name:           "function with parameters",
			source:         "def my_func(a, b, c):\n    return a + b + c",
			expectedName:   "my_func",
			expectedParams: []string{"a", "b", "c"},
			expectedDoc:    "",
			expectError:    false,
			description:    "Function with parameters should be parsed",
		},
		{
			name:           "function with docstring",
			source:         "def my_func():\n    \"This is a docstring\"\n    return 42",
			expectedName:   "my_func",
			expectedParams: []string{},
			expectedDoc:    "This is a docstring",
			expectError:    false,
			description:    "Function with docstring should be parsed",
		},
		{
			name:           "function with docstring and parameters",
			source:         "def my_func(a, b):\n    \"Add two numbers\"\n    return a + b",
			expectedName:   "my_func",
			expectedParams: []string{"a", "b"},
			expectedDoc:    "Add two numbers",
			expectError:    false,
			description:    "Function with docstring and parameters should be parsed",
		},
		{
			name:           "function with multi-line docstring",
			source:         "def my_func():\n    \"This is a\\nmulti-line docstring\"\n    return 42",
			expectedName:   "my_func",
			expectedParams: []string{},
			expectedDoc:    "This is a\nmulti-line docstring",
			expectError:    false,
			description:    "Function with multi-line docstring should be parsed",
		},
		{
			name:           "function with complex body",
			source:         "def my_func(x):\n    if x > 0:\n        return x * 2\n    else:\n        return 0",
			expectedName:   "my_func",
			expectedParams: []string{"x"},
			expectedDoc:    "",
			expectError:    false,
			description:    "Function with complex body should be parsed",
		},
		{
			name:           "no function definition",
			source:         "x = 42",
			expectedName:   "",
			expectedParams: nil,
			expectedDoc:    "",
			expectError:    true,
			description:    "Code without function definition should be rejected",
		},
		{
			name:           "multiple function definitions",
			source:         "def func1():\n    return 1\ndef func2():\n    return 2",
			expectedName:   "",
			expectedParams: nil,
			expectedDoc:    "",
			expectError:    true,
			description:    "Code with multiple function definitions should be rejected",
		},
		{
			name:           "function with other top-level statements",
			source:         "x = 42\ndef func():\n    return x",
			expectedName:   "",
			expectedParams: nil,
			expectedDoc:    "",
			expectError:    true,
			description:    "Code with other top-level statements should be rejected",
		},
		{
			name:           "function with load statement",
			source:         "load('module', 'func')\ndef my_func():\n    return 42",
			expectedName:   "",
			expectedParams: nil,
			expectedDoc:    "",
			expectError:    true,
			description:    "Code with load statement should be rejected",
		},
		{
			name:           "syntax error in function",
			source:         "def my_func():\n    return 42 +", // Missing operand
			expectedName:   "",
			expectedParams: nil,
			expectedDoc:    "",
			expectError:    true,
			description:    "Code with syntax error should be rejected",
		},
		{
			name:           "empty function",
			source:         "def my_func():\n    pass",
			expectedName:   "my_func",
			expectedParams: []string{},
			expectedDoc:    "",
			expectError:    false,
			description:    "Empty function should be parsed",
		},
		{
			name:           "function with single parameter",
			source:         "def my_func(x):\n    return x",
			expectedName:   "my_func",
			expectedParams: []string{"x"},
			expectedDoc:    "",
			expectError:    false,
			description:    "Function with single parameter should be parsed",
		},
		{
			name:           "function with docstring and complex body",
			source:         "def my_func(x, y):\n    \"Process two values\"\n    if x > y:\n        return x - y\n    else:\n        return y - x",
			expectedName:   "my_func",
			expectedParams: []string{"x", "y"},
			expectedDoc:    "Process two values",
			expectError:    false,
			description:    "Function with docstring and complex body should be parsed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info, err := ParseFunction(tt.source)
			if tt.expectError {
				if err == nil {
					t.Errorf("ParseFunction() expected error but got none for: %s", tt.description)
				}
			} else {
				if err != nil {
					t.Errorf("ParseFunction() unexpected error: %v for: %s", err, tt.description)
				}
				if info == nil {
					t.Errorf("ParseFunction() returned nil info for: %s", tt.description)
					return
				}
				if info.Name != tt.expectedName {
					t.Errorf("ParseFunction() name = %v, want %v for: %s", info.Name, tt.expectedName, tt.description)
				}
				if !slicesEqual(info.Params, tt.expectedParams) {
					t.Errorf("ParseFunction() params = %v, want %v for: %s", info.Params, tt.expectedParams, tt.description)
				}
				if info.Docstring != tt.expectedDoc {
					t.Errorf("ParseFunction() docstring = %v, want %v for: %s", info.Docstring, tt.expectedDoc, tt.description)
				}
			}
		})
	}
}

// Helper function to compare slices
func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i, v := range a {
		if v != b[i] {
			return false
		}
	}
	return true
}

func TestParseCallSnippet(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		snippet, err := ParseCallSnippet("# comment\nmodule.tool('arg1', 'arg2')")
		if err != nil {
			t.Fatalf("ParseCallSnippet() unexpected error: %v", err)
		}

		if snippet.FunctionName != "tool" || snippet.ModuleName != "module" {
			t.Fatalf("unexpected names: module=%q func=%q", snippet.ModuleName, snippet.FunctionName)
		}

		if snippet.ExprString != "module.tool('arg1','arg2')" {
			t.Fatalf("unexpected ExprString: %q", snippet.ExprString)
		}

		if snippet.Docstring != "comment" {
			t.Fatalf("unexpected Docstring: %q", snippet.Docstring)
		}

		// Verify we have 2 arguments
		if len(snippet.Args) != 2 {
			t.Fatalf("expected 2 args, got %d", len(snippet.Args))
		}
	})

	t.Run("options", func(t *testing.T) {
		var validatorCalls int
		opts := ParseCallSnippetOptions{
			ValidateExpressions: []func(syntax.Expr) error{
				func(expr syntax.Expr) error {
					validatorCalls++
					return nil
				},
			},
			RequireFunctionCall: true,
			MinArgs:             2,
		}

		snippet, err := ParseCallSnippet("foo.bar('x', 'y')", opts)
		if err != nil {
			t.Fatalf("ParseCallSnippet() unexpected error: %v", err)
		}
		if validatorCalls != 1 {
			t.Fatalf("expected validator to run once, got %d", validatorCalls)
		}
		if len(snippet.Args) != 2 {
			t.Fatalf("expected 2 args, got %d", len(snippet.Args))
		}

		if _, callErr := ParseCallSnippet("foo.bar('only_one')", opts); callErr == nil {
			t.Fatalf("expected min-arg validation error but got nil")
		}

		allowLiterals := ParseCallSnippetOptions{
			RequireFunctionCall: false,
		}
		snippet, err = ParseCallSnippet("'literal'", opts, allowLiterals)
		if err != nil {
			t.Fatalf("ParseCallSnippet() unexpected error with allowLiterals: %v", err)
		}
		if snippet.Call != nil {
			t.Fatalf("expected Call to be nil when RequireFunctionCall is false")
		}
	})
}

func TestNormalizeExpression(t *testing.T) {
	tests := []struct {
		name        string
		expr        string
		expected    string
		description string
	}{
		{
			name:        "simple expression",
			expr:        "my_func()",
			expected:    "my_func()",
			description: "Simple expression should be normalized",
		},
		{
			name:        "expression with extra whitespace",
			expr:        "  my_func(  arg1  ,  arg2  )  ",
			expected:    "my_func(  arg1  ,  arg2  )",
			description: "Expression with extra whitespace should be normalized",
		},
		{
			name:        "expression with newlines",
			expr:        "my_func(\n  arg1,\n  arg2\n)",
			expected:    "my_func(arg1,arg2)",
			description: "Expression with newlines should be normalized",
		},
		{
			name:        "expression with tabs",
			expr:        "my_func(\targ1,\targ2\t)",
			expected:    "my_func(arg1,arg2)",
			description: "Expression with tabs should be normalized",
		},
		{
			name:        "complex expression",
			expr:        "func(  [1,2,3]  ,  {'key': 'value'}  ,  x + y  )",
			expected:    "func([1,2,3],{'key':'value'},x+y)",
			description: "Complex expression should be normalized",
		},
		{
			name:        "binary expression",
			expr:        "a  +  b  *  c",
			expected:    "a+b*c",
			description: "Binary expression should be normalized",
		},
		{
			name:        "conditional expression",
			expr:        "a  if  b  else  c",
			expected:    "a if b else c",
			description: "Conditional expression should be normalized",
		},
		{
			name:        "list expression",
			expr:        "[  a  ,  b  ,  c  ]",
			expected:    "[a,b,c]",
			description: "List expression should be normalized",
		},
		{
			name:        "dict expression",
			expr:        "{  'key1'  :  'value1'  ,  'key2'  :  'value2'  }",
			expected:    "{'key1':'value1','key2':'value2'}",
			description: "Dict expression should be normalized",
		},
		{
			name:        "comprehension expression",
			expr:        "[  x  for  x  in  range(10)  if  x  >  5  ]",
			expected:    "[x for x in range(10) if x>5]",
			description: "Comprehension expression should be normalized",
		},
		{
			name:        "slice expression",
			expr:        "arr[  1  :  10  :  2  ]",
			expected:    "arr[1:10:2]",
			description: "Slice expression should be normalized",
		},
		{
			name:        "index expression",
			expr:        "arr[  0  ]",
			expected:    "arr[0]",
			description: "Index expression should be normalized",
		},
		{
			name:        "dot expression",
			expr:        "obj  .  attr",
			expected:    "obj.attr",
			description: "Dot expression should be normalized",
		},
		{
			name:        "unary expression",
			expr:        "  -  x",
			expected:    "-  x",
			description: "Unary expression should be normalized",
		},
		{
			name:        "parenthesized expression",
			expr:        "(  a  +  b  )",
			expected:    "(a+b)",
			description: "Parenthesized expression should be normalized",
		},
		{
			name:        "invalid expression",
			expr:        "my_func(arg1, arg2 +", // Missing operand
			expected:    "my_func(arg1, arg2 +", // Should return trimmed original
			description: "Invalid expression should return trimmed original",
		},
		{
			name:        "empty expression",
			expr:        "",
			expected:    "",
			description: "Empty expression should return empty string",
		},
		{
			name:        "whitespace only",
			expr:        "   \n  \t  ",
			expected:    "",
			description: "Whitespace only expression should return empty string",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := NormalizeExpression(tt.expr)
			if result != tt.expected {
				t.Errorf("NormalizeExpression() = %v, want %v for: %s", result, tt.expected, tt.description)
			}
		})
	}
}

func TestParseExpression(t *testing.T) {
	tests := []struct {
		name        string
		expr        string
		expectError bool
		description string
	}{
		{
			name:        "valid simple expression",
			expr:        "my_func()",
			expectError: false,
			description: "Valid simple expression should be parsed",
		},
		{
			name:        "valid complex expression",
			expr:        "func(param('module', 'key'), 42 + 10)",
			expectError: false,
			description: "Valid complex expression should be parsed",
		},
		{
			name:        "valid binary expression",
			expr:        "a + b * c",
			expectError: false,
			description: "Valid binary expression should be parsed",
		},
		{
			name:        "valid conditional expression",
			expr:        "a if b else c",
			expectError: false,
			description: "Valid conditional expression should be parsed",
		},
		{
			name:        "valid list expression",
			expr:        "[1, 2, 3]",
			expectError: false,
			description: "Valid list expression should be parsed",
		},
		{
			name:        "valid dict expression",
			expr:        "{'key': 'value'}",
			expectError: false,
			description: "Valid dict expression should be parsed",
		},
		{
			name:        "valid comprehension expression",
			expr:        "[x for x in range(10) if x > 5]",
			expectError: false,
			description: "Valid comprehension expression should be parsed",
		},
		{
			name:        "valid slice expression",
			expr:        "arr[1:10:2]",
			expectError: false,
			description: "Valid slice expression should be parsed",
		},
		{
			name:        "valid index expression",
			expr:        "arr[0]",
			expectError: false,
			description: "Valid index expression should be parsed",
		},
		{
			name:        "valid dot expression",
			expr:        "obj.attr",
			expectError: false,
			description: "Valid dot expression should be parsed",
		},
		{
			name:        "valid unary expression",
			expr:        "-x",
			expectError: false,
			description: "Valid unary expression should be parsed",
		},
		{
			name:        "valid parenthesized expression",
			expr:        "(a + b)",
			expectError: false,
			description: "Valid parenthesized expression should be parsed",
		},
		{
			name:        "invalid expression - syntax error",
			expr:        "my_func(arg1, arg2 +", // Missing operand
			expectError: true,
			description: "Invalid expression with syntax error should be rejected",
		},
		{
			name:        "invalid expression - incomplete",
			expr:        "my_func(arg1, arg2", // Missing closing paren
			expectError: true,
			description: "Invalid incomplete expression should be rejected",
		},
		{
			name:        "invalid expression - empty",
			expr:        "",
			expectError: true,
			description: "Empty expression should be rejected",
		},
		{
			name:        "invalid expression - whitespace only",
			expr:        "   \n  \t  ",
			expectError: true,
			description: "Whitespace only expression should be rejected",
		},
		{
			name:        "invalid expression - statement",
			expr:        "x = 42", // This is a statement, not an expression
			expectError: true,
			description: "Statement should be rejected",
		},
		{
			name:        "invalid expression - function definition",
			expr:        "def func(): pass", // This is a statement, not an expression
			expectError: true,
			description: "Function definition should be rejected",
		},
		{
			name:        "invalid expression - if statement",
			expr:        "if True: pass", // This is a statement, not an expression
			expectError: true,
			description: "If statement should be rejected",
		},
		{
			name:        "invalid expression - for loop",
			expr:        "for x in range(10): pass", // This is a statement, not an expression
			expectError: true,
			description: "For loop should be rejected",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expr, err := ParseExpression(tt.expr)
			if tt.expectError {
				if err == nil {
					t.Errorf("ParseExpression() expected error but got none for: %s", tt.description)
				}
			} else {
				if err != nil {
					t.Errorf("ParseExpression() unexpected error: %v for: %s", err, tt.description)
				}
				if expr == nil {
					t.Errorf("ParseExpression() returned nil expression for: %s", tt.description)
				}
			}
		})
	}
}
