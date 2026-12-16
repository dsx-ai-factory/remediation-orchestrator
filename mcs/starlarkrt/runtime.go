// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package starlarkrt hosts trusted local renderer scripts so MCS services can
// extend command responses without embedding application protocols.
package starlarkrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrenderer "github.com/dsx-ai-factory/remediation-orchestrator/mcs/renderer"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

// Options bounds callbacks so one broken renderer cannot indefinitely block its
// route or prevent shutdown. Print receives script print output, not SSH output.
type Options struct {
	CallbackTimeout time.Duration
	Print           func(string)
}

// Runtime shares the core command parser and state machine with ordinary MCS
// commands; a renderer can replace responses without reimplementing effects.
type Runtime struct {
	ctx     context.Context
	cluster *mcs.ClusterState
	handler *simcore.ClusterCommandHandler
	options Options
	turn    chan struct{}

	mu          sync.Mutex
	routes      *mcsrenderer.Table
	configuring bool
	loaded      bool
}

// New keeps renderers optional so ordinary MCS behavior remains available
// without a separate script bundle.
func New(ctx context.Context, cluster *mcs.ClusterState, options Options) *Runtime {
	if options.CallbackTimeout <= 0 {
		options.CallbackTimeout = 30 * time.Second
	}
	runtime := &Runtime{
		ctx: ctx, cluster: cluster, handler: simcore.NewClusterCommandHandler(cluster), options: options,
		turn: make(chan struct{}, 1), routes: mcsrenderer.NewTable(cluster),
	}
	runtime.turn <- struct{}{}
	return runtime
}

// Load requires an explicit root because renderers are trusted local code, not
// workflows fetched from a deployment. Symlinks and imports stay inside that root.
// The entry module must export configure(cluster, config).
func (r *Runtime) Load(root, script string, config *starlark.Dict) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loaded || r.configuring {
		return errors.New("renderer is already loaded")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(absolute)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.ctx, r.options.CallbackTimeout)
	defer cancel()
	thread, stop := r.thread(ctx, "mcs renderer load")
	defer stop()
	cache := map[string]starlark.StringDict{}
	active := map[string]bool{}
	host := HostModule(r.ctx)
	builtins := scriptrt.CoreStarlarkBuiltins()
	thread.Load = func(thread *starlark.Thread, module string) (starlark.StringDict, error) {
		if contextErr := ctx.Err(); contextErr != nil {
			return nil, contextErr
		}
		if module == "mcs_runtime" {
			return host, nil
		}
		path, resolveErr := resolveFile(root, module)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if globals, ok := cache[path]; ok {
			return globals, nil
		}
		if active[path] {
			return nil, fmt.Errorf("cyclic renderer load: %s", module)
		}
		active[path] = true
		defer delete(active, path)
		globals, execErr := starlark.ExecFileOptions(&syntax.FileOptions{Set: true, Recursion: true}, thread, path, nil, builtins)
		if execErr == nil {
			globals.Freeze()
			cache[path] = globals
		}
		return globals, execErr
	}
	globals, err := thread.Load(thread, script)
	if err != nil {
		return rendererError(err)
	}
	configure, ok := globals["configure"].(starlark.Callable)
	if !ok {
		return errors.New("renderer must export configure(cluster, config)")
	}
	if config == nil {
		config = starlark.NewDict(0)
	}
	r.configuring = true
	_, err = starlark.Call(thread, configure, starlark.Tuple{r, config}, nil)
	if err == nil {
		err = ctx.Err()
	}
	r.configuring = false
	if err != nil {
		r.routes = mcsrenderer.NewTable(r.cluster)
		return rendererError(err)
	}
	r.loaded = true
	return nil
}

func resolveFile(root, name string) (string, error) {
	if filepath.IsAbs(name) {
		return "", fmt.Errorf("expected root-relative renderer path: %q", name)
	}
	path, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("renderer path escapes root: %q", name)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("renderer path is not a regular file: %q", name)
	}
	return path, nil
}

// HandleCommand preserves grouped-shell control flow and per-route selection
// order, so callback sequence numbers agree with the state transitions they see.
func (r *Runtime) HandleCommand(target, command string) *simcore.CommandResult {
	return r.HandleCommandWithEnvironment(target, command, nil)
}

// NeedsCommandEnvironment preserves streaming when no renderer needs SSH inputs.
func (r *Runtime) NeedsCommandEnvironment() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.routes.HasRoutes()
}

// HandleCommandWithEnvironment keeps renderer settings local to each request so
// concurrent commands cannot overwrite one another's configuration.
func (r *Runtime) HandleCommandWithEnvironment(target, command string, environment map[string]string) *simcore.CommandResult {
	r.mu.Lock()
	selected := r.routes.Reserve(target, command, "")
	r.mu.Unlock()
	return selected.Handle(r.ctx, r.handler, target, command, environment, r.runRenderer)
}

func (r *Runtime) runRenderer(name string, call func(*starlark.Thread) error) error {
	select {
	case <-r.turn:
	case <-r.ctx.Done():
		return r.ctx.Err()
	}
	defer func() { r.turn <- struct{}{} }()
	ctx, cancel := context.WithTimeout(r.ctx, r.options.CallbackTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	thread, stop := r.thread(ctx, name)
	defer stop()
	err := call(thread)
	if contextErr := ctx.Err(); contextErr != nil {
		return contextErr
	}
	return err
}

func (r *Runtime) thread(ctx context.Context, name string) (*starlark.Thread, func()) {
	thread := &starlark.Thread{Name: name, Print: func(_ *starlark.Thread, text string) {
		if r.options.Print != nil {
			r.options.Print(text)
		}
	}}
	thread.SetMaxExecutionSteps(10_000_000)
	thread.SetLocal(hostContextKey, ctx)
	stop := context.AfterFunc(ctx, func() { thread.Cancel(ctx.Err().Error()) })
	return thread, func() { stop() }
}

func rendererError(err error) error {
	var eval *starlark.EvalError
	if errors.As(err, &eval) {
		return errors.New(eval.Backtrace())
	}
	return err
}

func (r *Runtime) String() string        { return "<mcs renderer cluster>" }
func (r *Runtime) Type() string          { return "mcs" }
func (r *Runtime) Freeze()               {}
func (r *Runtime) Truth() starlark.Bool  { return starlark.True }
func (r *Runtime) Hash() (uint32, error) { return 0, errors.New("unhashable type: mcs") }
func (r *Runtime) AttrNames() []string   { return []string{"on_render"} }
func (r *Runtime) Attr(name string) (starlark.Value, error) {
	switch name {
	case "on_render":
		return starlark.NewBuiltin("mcs.on_render", r.onRender), nil
	default:
		return nil, nil
	}
}

func (r *Runtime) onRender(thread *starlark.Thread, builtin *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	// Registration belongs to configure; allowing it in a callback would reorder
	// already selected commands and mutate routes during concurrent execution.
	if !r.configuring {
		return nil, errors.New("mcs.on_render is only available inside configure")
	}
	return r.routes.OnRender(thread, builtin, args, kwargs)
}
