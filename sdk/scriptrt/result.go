// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"encoding/json"
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// A builtin may return a callback's EvalError unchanged; only its own Go
// result error has the selected builtin as its origin.
func directGoFailure(err error, callee *starlark.Builtin) error {
	if evalErr, ok := err.(*starlark.EvalError); ok {
		if callErr, ok := evalErr.Unwrap().(*goCallError); ok && callErr.origin == callee {
			return callErr.cause
		}
	}
	return nil
}

func makeTryFn(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("try_fn: expected a callable as the first positional argument")
	}
	callable, ok := args[0].(*starlark.Builtin)
	if !ok {
		return nil, fmt.Errorf("try_fn: expected a builtin, got %s", args[0].Type())
	}
	for _, kwarg := range kwargs {
		if kwarg[0] == starlark.String("maestro") {
			return nil, fmt.Errorf("try_fn: maestro cannot be supplied")
		}
	}
	value, err := starlark.Call(thread, callable, args[1:], kwargs)
	if err != nil {
		if cause := directGoFailure(err, callable); cause != nil {
			return Err(starlark.String(cause.Error())), nil
		}
		return value, err
	}
	return Ok(value), nil
}

// Result represents a Rust-like Result type for Starlark
type Result struct {
	value starlark.Value
	err   starlark.Value
}

// NewResult creates a new Result with both value and error
func NewResult(value, err starlark.Value) *Result {
	if value == nil {
		value = starlark.None
	}
	if err == nil {
		err = starlark.None
	}
	return &Result{value: value, err: err}
}

// Ok creates a successful Result
func Ok(value starlark.Value) *Result {
	if value == nil {
		value = starlark.None
	}
	return &Result{value: value, err: starlark.None}
}

// Err creates an error Result
func Err(err starlark.Value) *Result {
	if err == nil {
		err = starlark.None
	}
	return &Result{value: starlark.None, err: err}
}

// String implements starlark.Value
func (r *Result) String() string {
	if r.err == starlark.None {
		return fmt.Sprintf("Ok(%s)", r.value.String())
	}
	return fmt.Sprintf("Err(%s)", r.err.String())
}

// Type implements starlark.Value
func (r *Result) Type() string {
	return "Result"
}

// Freeze implements starlark.Value
func (r *Result) Freeze() {
	if r.value != nil {
		r.value.Freeze()
	}
	if r.err != nil {
		r.err.Freeze()
	}
}

// Truth implements starlark.Value - Results are always truthy
func (r *Result) Truth() starlark.Bool {
	return starlark.True
}

// Hash implements starlark.Value
func (r *Result) Hash() (uint32, error) {
	return 0, fmt.Errorf("unhashable type: Result")
}

// Attr implements starlark.HasAttrs
func (r *Result) Attr(name string) (starlark.Value, error) {
	switch name {
	case "value":
		return r.value, nil
	case "error":
		return r.err, nil
	case "is_ok":
		return starlark.NewBuiltin("is_ok", r.isOk), nil
	case "is_err":
		return starlark.NewBuiltin("is_err", r.isErr), nil
	case "unwrap":
		return starlark.NewBuiltin("unwrap", r.unwrap), nil
	case "unwrap_or":
		return starlark.NewBuiltin("unwrap_or", r.unwrapOr), nil
	case "expect":
		return starlark.NewBuiltin("expect", r.expect), nil
	default:
		return nil, nil
	}
}

// AttrNames implements starlark.HasAttrs
func (r *Result) AttrNames() []string {
	return []string{"value", "error", "is_ok", "is_err", "unwrap", "unwrap_or", "expect"}
}

func (r *Result) Attrs() StarDict {
	return StarDict{
		"value": &docStarValue{
			doc:      "The success value, or None when the result is an error.",
			starType: "any",
		},
		"error": &docStarValue{
			doc:      "The error value, or None when the result is successful.",
			starType: "any",
		},
		"is_ok": &docStarFn{
			doc: "Returns True when the result contains a success value.",
			returns: []ArgType{
				{Name: "result", Type: "bool", Doc: "Whether the result is successful."},
			},
		},
		"is_err": &docStarFn{
			doc: "Returns True when the result contains an error.",
			returns: []ArgType{
				{Name: "result", Type: "bool", Doc: "Whether the result contains an error."},
			},
		},
		"unwrap": &docStarFn{
			doc: "Returns the success value, or fails if the result contains an error.",
			returns: []ArgType{
				{Name: "value", Type: "any", Doc: "The success value."},
			},
		},
		"unwrap_or": &docStarFn{
			doc: "Returns the success value, or the provided default when the result contains an error.",
			params: []ArgType{
				{Name: "default", Type: "any", Doc: "Fallback value to return when the result contains an error."},
			},
			returns: []ArgType{
				{Name: "value", Type: "any", Doc: "The success value or default value."},
			},
		},
		"expect": &docStarFn{
			doc: "Returns the success value, or fails with msg and the stored error.",
			params: []ArgType{
				{Name: "msg", Type: "string", Doc: "Message to include when the result contains an error."},
			},
			returns: []ArgType{
				{Name: "value", Type: "any", Doc: "The success value."},
			},
		},
	}
}

// MarshalJSON implements json.Marshaler for proper serialization
func (r *Result) MarshalJSON() ([]byte, error) {
	if r.err == starlark.None {
		// Success case - Ok(value)
		valueInterface, err := FromStarValue(r.value)
		if err != nil {
			return nil, fmt.Errorf("failed to convert Result value to interface{}: %w", err)
		}
		return json.Marshal(map[string]interface{}{
			"type":  "Ok",
			"value": valueInterface,
		})
	} else {
		// Error case - Err(error)
		errorInterface, err := FromStarValue(r.err)
		if err != nil {
			return nil, fmt.Errorf("failed to convert Result error to interface{}: %w", err)
		}
		return json.Marshal(map[string]interface{}{
			"type":  "Err",
			"error": errorInterface,
		})
	}
}

// IsErr returns true if this Result contains an error.
func (r *Result) IsErr() bool {
	return r.err != starlark.None
}

// Method implementations

func (r *Result) isOk(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("is_ok: got %d arguments, want 0", len(args))
	}
	return starlark.Bool(r.err == starlark.None), nil
}

func (r *Result) isErr(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("is_err: got %d arguments, want 0", len(args))
	}
	return starlark.Bool(r.err != starlark.None), nil
}

func (r *Result) unwrap(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) > 0 || len(kwargs) > 0 {
		return nil, fmt.Errorf("unwrap: got %d arguments, want 0", len(args))
	}
	if r.err != starlark.None {
		return nil, fmt.Errorf("called unwrap() on an Err value: %s", r.err.String())
	}
	return r.value, nil
}

func (r *Result) unwrapOr(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var defaultValue starlark.Value
	if err := starlark.UnpackArgs("unwrap_or", args, kwargs, "default", &defaultValue); err != nil {
		return nil, err
	}
	if r.err == starlark.None {
		return r.value, nil
	}
	return defaultValue, nil
}

func (r *Result) expect(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var msg string
	if err := starlark.UnpackArgs("expect", args, kwargs, "msg", &msg); err != nil {
		return nil, err
	}
	if r.err != starlark.None {
		return nil, fmt.Errorf("%s: %s", msg, r.err.String())
	}
	return r.value, nil
}

// resultModule creates the Result module for Starlark
func resultModule() starlark.StringDict {
	return starlark.StringDict{
		"result": starlark.NewBuiltin("result", makeResult),
		"ok":     starlark.NewBuiltin("ok", makeOk),
		"err":    starlark.NewBuiltin("err", makeErr),
	}
}

func makeResult(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var value, err starlark.Value = starlark.None, starlark.None
	if err := starlark.UnpackArgs("Result", args, kwargs, "value?", &value, "error?", &err); err != nil {
		return nil, err
	}
	return NewResult(value, err), nil
}

func makeOk(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var value starlark.Value
	if err := starlark.UnpackArgs("Ok", args, kwargs, "value", &value); err != nil {
		return nil, err
	}
	return Ok(value), nil
}

func makeErr(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var err starlark.Value
	if err := starlark.UnpackArgs("Err", args, kwargs, "error", &err); err != nil {
		return nil, err
	}
	return Err(err), nil
}
