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

func runtimeFromThread(thread *starlark.Thread) (*Runtime, error) {
	rt, ok := thread.Local(runtimeKey).(*Runtime)
	if !ok {
		return nil, errors.New("the thread does not run a script")
	}
	return rt, nil
}

// ToStarValue converts a Go value for the script that thread runs. The functions of
// the value are named after name.
func ToStarValue(thread *starlark.Thread, value any, name string) (starlark.Value, error) {
	rt, err := runtimeFromThread(thread)
	if err != nil {
		return nil, err
	}
	return toStarValueWithName(rt, reflect.ValueOf(value), name)
}

// CallFunction calls fn on thread with Go arguments, and returns its result as a Go
// value.
func CallFunction(thread *starlark.Thread, fn starlark.Callable, args ...any) (any, error) {
	rt, err := runtimeFromThread(thread)
	if err != nil {
		return nil, err
	}
	starArgs, err := MakeTuple(rt, args)
	if err != nil {
		return nil, fmt.Errorf("failed to make args: %w", err)
	}
	result, err := starlark.Call(thread, fn, starArgs, nil)
	if err != nil {
		return nil, err
	}
	return FromStarValue(result)
}

// ExecuteFnForScript calls fn like ExecuteFn, for the script that thread runs. It is
// for a workflow coroutine that goes on after the module function that started it has
// returned. fn logs under that script, also when a helper file defines it.
func ExecuteFnForScript(ctx workflow.Context, thread *starlark.Thread, fn *starlark.Function, args map[string]any) (*ExecuteHandle, error) {
	rt, err := runtimeFromThread(thread)
	if err != nil {
		return nil, err
	}
	logger, _ := thread.Local(loggerKey).(scriptLogger)
	callback := &Callback{fn: fn, owner: callbackOwner{rt: rt, name: logger.script}}
	return callback.Execute(ctx, args)
}
