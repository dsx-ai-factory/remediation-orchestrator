// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"errors"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const runRetirementKey = "run-retirement"

// ErrRunRetired is returned instead of starting work in a run that accepted a
// continue-as-new and is only finishing its own cleanup.
var ErrRunRetired = errors.New("the workflow run has handed over to a new run, so it starts no new work")

// retiredRunCommandFenceVersion gates the command fence of a retired run. It
// is decided at retirement, only on a worker with
// temporalutil.CommandFenceInterceptor; a run that retired without the
// marker replays the commands it recorded after retiring.
const retiredRunCommandFenceVersion = "retired-run-command-fence"

// runRetirement is a run's retirement state. cancels are the contexts of
// WithCancelOnRetire, which the workflow's cancellation does not reach;
// fenced records whether the command fence applies to the retired run.
type runRetirement struct {
	retired bool
	fenced  bool
	cancels []workflow.CancelFunc
}

// WithRunRetirement returns a context in which Retire can retire the run;
// derived contexts, including disconnected ones, share its state. Once
// retired, workflowexec child starts and Starlark calls guarded by
// scriptrt.CallGuardHook fail immediately before their command. On a worker
// with temporalutil.CommandFenceInterceptor, the command fence also refuses
// every activity, local activity, child workflow, signal and cancellation
// request to another workflow, even from a native call already waiting at
// retirement; only contexts marked with temporalutil.WithTrustedCleanup pass.
func WithRunRetirement(ctx workflow.Context) workflow.Context {
	state := &runRetirement{}
	guard := func() error {
		if state.retired {
			return ErrRunRetired
		}
		return nil
	}
	ctx = workflowexec.WithChildStartGuard(ctx, guard)
	ctx = scriptrt.WithCallGuard(ctx, guard)
	ctx = temporalutil.WithCommandFence(ctx, func() error {
		if state.retired && state.fenced {
			return ErrRunRetired
		}
		return nil
	})
	return workflow.WithValue(ctx, runRetirementKey, state)
}

// Retire retires the run of ctx, which must derive from WithRunRetirement,
// and cancels the contexts of WithCancelOnRetire. It does not yield, so no
// other coroutine sees the run active afterwards.
func Retire(ctx workflow.Context) {
	state, ok := ctx.Value(runRetirementKey).(*runRetirement)
	if !ok || state.retired {
		return
	}
	state.retired = true
	// Only a fencing worker records the fence, so others keep their commands.
	state.fenced = temporalutil.CommandFenceInstalled(ctx) &&
		workflow.GetVersion(ctx, retiredRunCommandFenceVersion, workflow.DefaultVersion, 1) != workflow.DefaultVersion
	for _, cancel := range state.cancels {
		cancel()
	}
	state.cancels = nil
}

// RunRetired returns ErrRunRetired once the run of ctx is retired, else nil,
// including when ctx does not derive from WithRunRetirement. Check it
// without yielding before the command it guards.
func RunRetired(ctx workflow.Context) error {
	if state, ok := ctx.Value(runRetirementKey).(*runRetirement); ok && state.retired {
		return ErrRunRetired
	}
	return nil
}

// WithCancelOnRetire returns a child of ctx that Retire cancels, for work in
// a context disconnected from the workflow's cancellation, such as a
// cancellation handler. It is already cancelled if the run is retired. It
// returns ctx itself when ctx does not derive from WithRunRetirement.
func WithCancelOnRetire(ctx workflow.Context) workflow.Context {
	state, ok := ctx.Value(runRetirementKey).(*runRetirement)
	if !ok {
		return ctx
	}
	ctx, cancel := workflow.WithCancel(ctx)
	if state.retired {
		cancel()
	} else {
		state.cancels = append(state.cancels, cancel)
	}
	return ctx
}
