# starlarkutil Overview

The `starlarkutil` package provides helpers for parsing and validating Starlark snippets used across Remediation Orchestrator workflows.

## Parsing
- `ParseFunction`: parse a standalone function definition and capture its metadata, parameter list, docstring, and AST.
- `ParseCallSnippet`: parse an expression snippet (defaults to a function call) and customize validation with `ParseCallSnippetOptions`.
- `ParseExpression`: convert any raw expression string into a `syntax.Expr` for downstream analysis.
- `NormalizeExpression`, `FormatExpression`: emit canonical string forms for deterministic comparisons and hashing.

Examples:

```go
info, err := starlarkutil.ParseFunction(`
def tool_example(param):
    """does work"""
    return param
`)
// err == nil; info.Name == "tool_example"

_, err = starlarkutil.ParseFunction("x = 1")
// err != nil; not a single function definition

snippet, err := starlarkutil.ParseCallSnippet("module.tool('arg')")
// err == nil; defaults require a call expression

_, err = starlarkutil.ParseCallSnippet("'literal'")
// err != nil; no call expression present

expr, err := starlarkutil.ParseExpression("x + 1")
// err == nil; returns a syntax.Expr

_, err = starlarkutil.ParseExpression("x + ")
// err != nil; syntax error
```

## Validation
- `ValidateSingleExpression`: ensure the snippet is exactly one expression statement.
- `ValidateFunctionCall`: enforce argument counts and return the `*syntax.CallExpr`.
- `ExtractTopLevelFunctionCall`: unwrap parentheses and require a direct call.
- `ExtractFunctionName`: derive function and module names from a call expression.
- `ValidateFunctionInList`: gate calls by an allow-list.
- `ValidateNoDangerousOperations`, `ValidateNoDangerousStmt`: reject forbidden operations such as `load`.

Examples:

```go
expr, err := starlarkutil.ValidateSingleExpression("module.tool('arg')")
// err == nil; input is a single expression statement

_, err = starlarkutil.ValidateSingleExpression("x = 1\ny = 2")
// err != nil; multiple statements detected

call, err := starlarkutil.ValidateFunctionCall(expr, 2)
// err == nil; call has exactly two positional arguments

_, err = starlarkutil.ValidateFunctionCall(expr, 3)
// err != nil; wrong argument count

name, module := starlarkutil.ExtractFunctionName(call)
// name == "tool", module == "module"
```

## Call Analysis
- `CountFunctionCalls`: count how many times given functions appear inside an expression.
- `CountAllFunctionCalls`: count every call node in an expression.
- `CountFunctionCallsInArguments`: count calls inside the arguments of a specific call expression.

Examples:

```go
expr, _ := starlarkutil.ParseExpression("foo(bar(), baz.qux())")
starlarkutil.CountAllFunctionCalls(expr)
// returns 2 (foo + baz.qux)

starlarkutil.CountFunctionCalls(expr, []string{"foo"})
// returns 1

call, _ := starlarkutil.ValidateFunctionCall(expr, -1)
starlarkutil.CountFunctionCallsInArguments(call)
// returns 1 (bar inside foo's argument list)
```

## Expression Helpers
- `UnwrapParenExpr`: peel off nested parentheses to reach the underlying expression.
- Combine parsing, validation, and counting helpers to compose higher-level Starlark tooling.
