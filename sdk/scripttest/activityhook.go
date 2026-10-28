// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
	return c.e.runCallback(ctx, "on_activity "+activity, func(thread *starlark.Thread) error {
		return c.call(thread, callback.fn, activity, attempt, args)
	}, func(err error) error {
		var failure activityFailure
		if errors.As(err, &failure) {
			if !callback.retry {
				return temporal.NewNonRetryableApplicationError(failure.Error(), "", nil)
			}
			return err
		}
		err = fmt.Errorf("env.on_activity %s: %w", activity, err)
		c.e.Error(err)
		return err
	})
}

// activityFailure is the error a callback asked the attempt to fail with.
type activityFailure string

func (f activityFailure) Error() string { return string(f) }

func (c *activityCallbacks) call(thread *starlark.Thread, fn starlark.Callable, activity string, attempt int32, args []any) error {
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

// runCallback serializes access to test-owned Starlark values and error reports
// so callbacks cannot race with each other or the test thread.
func (e *execution) runCallback(ctx context.Context, name string, call func(*starlark.Thread) error, handleError func(error) error) error {
	select {
	case <-e.turn:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { e.turn <- struct{}{} }()

	thread := &starlark.Thread{Name: name, Print: func(_ *starlark.Thread, msg string) { fmt.Fprintln(e.Log, msg) }}
	stop := context.AfterFunc(ctx, func() { thread.Cancel(ctx.Err().Error()) })
	defer stop()
	starlarktest.SetReporter(thread, e)
	err := call(thread)
	if evalErr, ok := err.(*starlark.EvalError); ok {
		err = errors.New(evalErr.Backtrace())
	}
	if err != nil {
		return handleError(err)
	}
	return nil
}

// waiting lets activity callbacks run while the test thread waits for fn, and
// adds the backtraces of the scripts that failed it.
func (e *execution) waiting(thread *starlark.Thread, operation string, fn func() error) error {
	if err := checkRenderOperation(thread, operation); err != nil {
		return err
	}
	e.turn <- struct{}{}
	defer func() { <-e.turn }()
	return e.traces.annotate(fn())
}
