// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scripttest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	starlarkjson "github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/lib/json"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarktest"
	"go.temporal.io/sdk/temporal"
)

// activityCallbacks holds an environment's env.on_activity callbacks by
// activity name.
type activityCallbacks struct {
	e   *execution
	mu  sync.Mutex
	fns map[string]activityCallback
}

type activityCallback struct {
	fn    starlark.Callable
	retry bool
}

func (c *activityCallbacks) register(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var activity string
	var fn starlark.Callable
	retry := true
	if err := starlark.UnpackArgs("env.on_activity", args, kwargs, "activity", &activity, "fn", &fn, "retry?", &retry); err != nil {
		return nil, err
	}
	if module, name, ok := strings.Cut(activity, "/"); !ok || module == "" || name == "" {
		return nil, fmt.Errorf(`env.on_activity: activity %q must be "module/name"`, activity)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fns[activity] = activityCallback{fn: fn, retry: retry}
	return starlark.None, nil
}

// hook runs the activity's callback, if it has one, before each attempt.
func (c *activityCallbacks) hook(ctx context.Context, activity string, attempt int32, args []any) error {
	c.mu.Lock()
	callback, ok := c.fns[activity]
	c.mu.Unlock()
	if !ok {
		return nil
	}
	// Starlark values are not safe to share between threads, so a callback
	// runs only while the test thread waits on a workflow.
	select {
	case <-c.e.turn:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { c.e.turn <- struct{}{} }()
	err := c.call(ctx, callback.fn, activity, attempt, args)
	var failure activityFailure
	if errors.As(err, &failure) {
		if !callback.retry {
			return temporal.NewNonRetryableApplicationError(failure.Error(), "", nil)
		}
		return err
	}
	if err != nil {
		err = fmt.Errorf("env.on_activity %s: %w", activity, err)
		c.e.Error(err)
	}
	return err
}

// activityFailure is the error a callback asked the attempt to fail with.
type activityFailure string

func (f activityFailure) Error() string { return string(f) }

func (c *activityCallbacks) call(ctx context.Context, fn starlark.Callable, activity string, attempt int32, args []any) error {
	thread := &starlark.Thread{Name: "on_activity " + activity, Print: func(_ *starlark.Thread, msg string) { fmt.Fprintln(c.e.Log, msg) }}
	stop := context.AfterFunc(ctx, func() { thread.Cancel(ctx.Err().Error()) })
	defer stop()
	starlarktest.SetReporter(thread, c.e)
	values := make([]starlark.Value, len(args))
	for i, arg := range args {
		encoded, err := json.Marshal(arg)
		if err != nil {
			return fmt.Errorf("encode argument %d: %w", i, err)
		}
		if values[i], err = starlark.Call(thread, starlarkjson.Module.Members["decode"], starlark.Tuple{starlark.String(encoded)}, nil); err != nil {
			return fmt.Errorf("decode argument %d: %w", i, err)
		}
	}
	call := starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
		"activity": starlark.String(activity), "attempt": starlark.MakeInt(int(attempt)), "args": starlark.NewList(values),
	})
	result, err := starlark.Call(thread, fn, starlark.Tuple{call}, nil)
	if evalErr, ok := err.(*starlark.EvalError); ok {
		return errors.New(evalErr.Backtrace())
	}
	if err != nil {
		return err
	}
	switch result := result.(type) {
	case starlark.NoneType:
		return nil
	case starlark.String:
		return activityFailure(result)
	}
	return fmt.Errorf("callback must return None or a string, got %s", result.Type())
}

// waiting lets activity callbacks run while the test thread waits for fn, and
// adds the backtraces of the scripts that failed it.
func (e *execution) waiting(fn func() error) error {
	e.turn <- struct{}{}
	defer func() { <-e.turn }()
	return e.traces.annotate(fn())
}
