// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/sourcegraph/conc/panics"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// Dict is a dict that a script passed, in the order the script wrote it.
type Dict[K, V any] []DictItem[K, V]

// DictItem is one entry of a Dict.
type DictItem[K, V any] struct {
	Key   K
	Value V
}

// FuncOrValue is an argument for which a script can pass a function that computes the
// value, or the value itself. Func is nil when the script passed a value.
type FuncOrValue[F any] struct {
	Func  F
	Value any
}

// String is the default that a function's help shows.
func (f FuncOrValue[F]) String() string { return formatDefault(f.Value) }

// argumentConverter converts an argument for the binding that is being called.
type argumentConverter func(value starlark.Value, target reflect.Type) (reflect.Value, error)

// scriptArgument is a Go parameter type that converts its own parts.
type scriptArgument interface {
	fromScript(convert argumentConverter, value starlark.Value) error
	// scriptType is the type that the docs show.
	scriptType() reflect.Type
	// checkParts reports whether a script can pass the parts.
	checkParts(rt *Runtime) error
}

func (*Dict[K, V]) scriptType() reflect.Type     { return reflect.TypeFor[starlark.IterableMapping]() }
func (*FuncOrValue[F]) scriptType() reflect.Type { return reflect.TypeFor[any]() }

func (*Dict[K, V]) checkParts(rt *Runtime) error {
	_, keyErr := scriptParamType(rt, reflect.TypeFor[K]())
	_, valueErr := scriptParamType(rt, reflect.TypeFor[V]())
	return errors.Join(keyErr, valueErr)
}

func (*FuncOrValue[F]) checkParts(rt *Runtime) error {
	t := reflect.TypeFor[F]()
	if t.Kind() != reflect.Func {
		return fmt.Errorf("FuncOrValue needs a function type, not %s", t)
	}
	return checkFunctionType(rt, t)
}

func (d *Dict[K, V]) fromScript(convert argumentConverter, value starlark.Value) error {
	mapping, ok := value.(starlark.IterableMapping)
	if !ok {
		return fmt.Errorf("expected dict, got %s", value.Type())
	}
	for _, item := range mapping.Items() {
		key, err := convert(item[0], reflect.TypeFor[K]())
		if err != nil {
			return fmt.Errorf("key %s: %w", item[0], err)
		}
		val, err := convert(item[1], reflect.TypeFor[V]())
		if err != nil {
			return fmt.Errorf("value for key %s: %w", item[0], err)
		}
		var entry DictItem[K, V]
		reflect.ValueOf(&entry.Key).Elem().Set(key)
		reflect.ValueOf(&entry.Value).Elem().Set(val)
		*d = append(*d, entry)
	}
	return nil
}

func (f *FuncOrValue[F]) fromScript(convert argumentConverter, value starlark.Value) error {
	if _, ok := value.(starlark.Callable); ok {
		fn, err := convert(value, reflect.TypeFor[F]())
		if err != nil {
			return err
		}
		reflect.ValueOf(&f.Func).Elem().Set(fn)
		return nil
	}
	var err error
	f.Value, err = FromStarValue(value)
	return err
}

// scriptParamType returns the type that the docs show for a parameter of Go type t, or an
// error when a script can't pass one.
func scriptParamType(rt *Runtime, t reflect.Type) (string, error) {
	if arg, ok := reflect.New(t).Interface().(scriptArgument); ok {
		if err := arg.checkParts(rt); err != nil {
			return "", err
		}
		t = arg.scriptType()
	} else if t.Kind() == reflect.Func {
		if err := checkFunctionType(rt, t); err != nil {
			return "", err
		}
	}
	if isFunctionParam(t) {
		t = reflect.TypeFor[*starlark.Function]()
	}
	return toStarType(rt, t.String())
}

// checkFunctionType reports whether bindFunction can make a function of type t.
func checkFunctionType(rt *Runtime, t reflect.Type) error {
	if t.NumIn() == 0 || t.In(0) != reflect.TypeFor[workflow.Context]() || t.IsVariadic() {
		return fmt.Errorf("%s must take workflow.Context first, and a fixed number of arguments", t)
	}
	if n := t.NumOut(); n == 0 || n > 2 || t.Out(n-1) != reflectErrType {
		return fmt.Errorf("%s must return an error, or one result and an error", t)
	}
	if t.NumOut() == 2 && t.Out(0) != reflect.TypeFor[bool]() && t.Out(0) != reflect.TypeFor[any]() {
		return fmt.Errorf("%s must return bool or any, not %s", t, t.Out(0))
	}
	for i := 1; i < t.NumIn(); i++ {
		if _, err := toStarType(rt, t.In(i).String()); err != nil {
			return fmt.Errorf("%s: argument %d: %w", t, i, err)
		}
	}
	return nil
}

// bindFunction returns a Go function of type target that calls fn, which a script passed
// to the binding running on thread. The script function takes all the arguments, or none.
//
// The first argument is the context of the workflow coroutine that makes the call.
// Temporal does not allow two coroutines to share one, so fn runs on a thread of its own
// when a coroutine that the module started makes the call.
func bindFunction(rt *Runtime, thread *starlark.Thread, fn starlark.Callable, target reflect.Type) reflect.Value {
	call := func(in []reflect.Value) (starlark.Value, error) {
		ctx, _ := in[0].Interface().(workflow.Context)
		own, ok := TemporalWorkflowContextFromThread(thread)
		if !ok || ctx == nil || workflow.GetInfo(own).WorkflowExecution != workflow.GetInfo(ctx).WorkflowExecution {
			return nil, fmt.Errorf("function %s can only be called in the workflow run that passed it", fn.Name())
		}
		if own == ctx {
			return callScriptFunction(rt, thread, fn, in[1:])
		}
		running := thread.Clone()
		WithTemporalThreadModifier(ctx)(running)
		// Nothing catches a panic in a coroutine that the module started, and the workflow
		// would stop there.
		var result starlark.Value
		var err error
		if recovered := panics.Try(func() { result, err = callScriptFunction(rt, running, fn, in[1:]) }); recovered != nil {
			// A replay has another Go stack, so only the log shows it, not the script.
			workflow.GetLogger(ctx).Error("panic in a script's function", "function", fn.Name(), "panic", recovered.Value, "stack_trace", string(recovered.Stack))
			cause, ok := recovered.Value.(error)
			if !ok {
				cause = fmt.Errorf("%v", recovered.Value)
			}
			return nil, fmt.Errorf("panic in function %s: %w", fn.Name(), cause)
		}
		return result, err
	}
	return reflect.MakeFunc(target, func(in []reflect.Value) []reflect.Value {
		out := make([]reflect.Value, target.NumOut())
		for i := range out {
			out[i] = reflect.Zero(target.Out(i))
		}
		result, err := call(in)
		if err == nil && len(out) == 2 {
			var value reflect.Value
			if value, err = convertFunctionResult(result, target.Out(0)); err == nil {
				out[0] = value
			} else {
				err = fmt.Errorf("function %s: %w", fn.Name(), err)
			}
		}
		if err != nil {
			out[len(out)-1] = reflect.ValueOf(&err).Elem()
		}
		return out
	})
}

func callScriptFunction(rt *Runtime, thread *starlark.Thread, fn starlark.Callable, in []reflect.Value) (starlark.Value, error) {
	if f, ok := fn.(*starlark.Function); ok && f.NumParams() == 0 {
		in = nil
	}
	args := make([]any, len(in))
	for i, arg := range in {
		args[i] = arg.Interface()
	}
	starArgs, err := MakeTuple(rt, args)
	if err != nil {
		return nil, fmt.Errorf("failed to make args for function %s: %w", fn.Name(), err)
	}
	return starlark.Call(thread, fn, starArgs, nil)
}

func convertFunctionResult(result starlark.Value, target reflect.Type) (reflect.Value, error) {
	value, err := FromStarValue(result)
	if err != nil {
		return reflect.Value{}, err
	}
	got := reflect.ValueOf(value)
	if got.IsValid() && got.Type().AssignableTo(target) {
		return got, nil
	}
	if !got.IsValid() && target.Kind() == reflect.Interface {
		return reflect.Zero(target), nil
	}
	return reflect.Value{}, fmt.Errorf("must return %s, got %s", target, result.Type())
}
