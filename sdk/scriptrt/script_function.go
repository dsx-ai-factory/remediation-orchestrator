// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"errors"
	"fmt"
	"reflect"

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

// argumentConverter converts an argument for the binding that is being called.
type argumentConverter func(value starlark.Value, target reflect.Type) (reflect.Value, error)

// scriptArgument is a Go parameter type that converts its own parts.
type scriptArgument interface {
	fromScript(convert argumentConverter, value starlark.Value) error
	// scriptType is the type that the docs show.
	scriptType() reflect.Type
	// checkParts reports whether a script can pass the parts.
	checkParts() error
}

func (*Dict[K, V]) scriptType() reflect.Type     { return reflect.TypeFor[starlark.IterableMapping]() }
func (*FuncOrValue[F]) scriptType() reflect.Type { return reflect.TypeFor[any]() }

func (*Dict[K, V]) checkParts() error {
	return errors.Join(checkParamType(reflect.TypeFor[K]()), checkParamType(reflect.TypeFor[V]()))
}

func (*FuncOrValue[F]) checkParts() error {
	t := reflect.TypeFor[F]()
	if t.Kind() != reflect.Func {
		return fmt.Errorf("FuncOrValue needs a function type, not %s", t)
	}
	return checkParamType(t)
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

// checkParamType reports whether a script can pass an argument of Go type t. Only types
// with a function in them have rules.
func checkParamType(t reflect.Type) error {
	if arg, ok := reflect.New(t).Interface().(scriptArgument); ok {
		return arg.checkParts()
	}
	if t.Kind() != reflect.Func {
		return nil
	}
	if t.NumIn() == 0 || t.In(0) != reflect.TypeFor[workflow.Context]() || t.IsVariadic() {
		return fmt.Errorf("%s must take workflow.Context first, and a fixed number of arguments", t)
	}
	if n := t.NumOut(); n == 0 || n > 2 || t.Out(n-1) != reflectErrType {
		return fmt.Errorf("%s must return an error, or one result and an error", t)
	}
	if t.NumOut() == 2 && t.Out(0) != reflect.TypeFor[bool]() && t.Out(0) != reflect.TypeFor[any]() {
		return fmt.Errorf("%s must return bool or any, not %s", t, t.Out(0))
	}
	return nil
}

// bindFunction returns a Go function of type target that calls fn, which a script passed
// to the binding running on thread. The script function may leave out the last arguments.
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
		running := thread
		if own != ctx {
			running = thread.Clone()
			WithTemporalThreadModifier(ctx)(running)
		}
		return callScriptFunction(rt, running, fn, in[1:])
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
	if f, ok := fn.(*starlark.Function); ok && !f.HasVarargs() && f.NumParams() < len(in) {
		in = in[:f.NumParams()]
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
