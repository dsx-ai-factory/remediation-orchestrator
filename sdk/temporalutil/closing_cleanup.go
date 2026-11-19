// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"context"
	"fmt"
	"time"

	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

const closingRunKey = "closing-run"

// closingCleanupVersion gates running a closing run's cleanup with
// RegisterClosingCleanupActivity. Runs without the marker, including every
// run that closed before it existed, keep their recorded remote activities.
const closingCleanupVersion = "closing-run-cleanup-local-activity"

// closingCleanupTimeout bounds one closing cleanup, across its attempts.
var closingCleanupTimeout = Timeout{StartToClose: time.Minute, ScheduleToClose: 3 * time.Minute}

// closingCleanupAttempts caps the attempts of one closing cleanup.
const closingCleanupAttempts = 3

// WithClosingRun returns a context whose run is closing (cancelled or handed
// over to a new run, so it only cleans up) while closing returns true.
// Derived contexts, including disconnected ones, keep it. closing must not
// yield.
func WithClosingRun(ctx workflow.Context, closing func() bool) workflow.Context {
	return workflow.WithValue(ctx, closingRunKey, closing)
}

// ClosingRunCleanup reports whether a cleanup in ctx runs as a local activity
// of RegisterClosingCleanupActivity instead of a remote activity. A closing
// run can hold every pending-activity slot, so a remote cleanup would fail its
// workflow task on every retry; a local activity needs no slot and runs as
// trusted cleanup, which the command fence lets through.
//
// The closing check records nothing, so a run that is not closing keeps its
// commands. A closing run records closingCleanupVersion on first use, and
// that is the only version decided here, so a history that cleaned up
// remotely before the marker existed replays that way.
//
// Once the command fence refuses, which only happens in a run that recorded
// its fence at retirement, a remote cleanup would be refused, so the cleanup
// runs locally whatever closingCleanupVersion the run decided earlier, such
// as DefaultVersion for a run cancelled before this release. Its history
// still replays as recorded.
func ClosingRunCleanup(ctx workflow.Context) bool {
	closing, ok := ctx.Value(closingRunKey).(func() bool)
	if !ok || !closing() {
		return false
	}
	if CheckCommand(ctx) != nil {
		return true
	}
	return workflow.GetVersion(ctx, closingCleanupVersion, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}

// LocalActivityInput carries a local activity's input in memory; it is never
// recorded in history. The worker runs either RegisterClosingCleanupActivity's
// function, which takes LocalActivityInput, or, for a module loaded per
// tenant, the dynamic activity, which resolves the same cached module
// instance as the tenant's remote activities and takes converter.EncodedValues.
// Get hands the input over unencoded to that resolved function.
type LocalActivityInput[I any] struct {
	Value I
}

var _ converter.EncodedValues = LocalActivityInput[struct{}]{}

// HasValues implements converter.EncodedValues.
func (LocalActivityInput[I]) HasValues() bool { return true }

// Get implements converter.EncodedValues, for one pointer to
// LocalActivityInput[I].
func (in LocalActivityInput[I]) Get(valuePtrs ...any) error {
	if len(valuePtrs) != 1 {
		return fmt.Errorf("local activity input decodes into one value, not %d", len(valuePtrs))
	}
	ptr, ok := valuePtrs[0].(*LocalActivityInput[I])
	if !ok {
		return fmt.Errorf("local activity input decodes into %T, not %T", in, valuePtrs[0])
	}
	*ptr = in
	return nil
}

// ClosingCleanupActivityFunc runs, as a local activity, an activity that
// RegisterClosingCleanupActivity registered.
type ClosingCleanupActivityFunc[I, O any] func(ctx workflow.Context, i I) Future[O]

// RegisterClosingCleanupActivity registers activityFunc as
// moduleName/activityName for a closing run's cleanup. Running by name
// reaches the module instance that serves the tenant's remote activities (see
// LocalActivityInput), not a per-tenant workflow's binding-only module. It
// runs as trusted cleanup (see WithTrustedCleanup), makes at most
// closingCleanupAttempts attempts within closingCleanupTimeout, and must
// return a small result, since a local activity's result and failure are
// recorded in history.
func RegisterClosingCleanupActivity[I, O any](
	w worker.Worker,
	moduleName, activityName string,
	activityFunc func(ctx context.Context, i I) (*O, error),
) ClosingCleanupActivityFunc[I, O] {
	w.RegisterActivity(fmt.Sprintf("%s/%s", moduleName, activityName), func(ctx context.Context, in LocalActivityInput[I]) (*O, error) {
		return activityFunc(ctx, in.Value)
	})
	return NewClosingCleanupActivity[I, O](moduleName, activityName)
}

// NewClosingCleanupActivity runs a local activity registered with
// RegisterClosingCleanupActivity, for workflow code that holds no instance of
// its module.
func NewClosingCleanupActivity[I, O any](moduleName, activityName string) ClosingCleanupActivityFunc[I, O] {
	fullActivityName := fmt.Sprintf("%s/%s", moduleName, activityName)
	return func(ctx workflow.Context, i I) Future[O] {
		ctx = WithTrustedCleanup(ctx)
		ctx = workflow.WithLocalActivityOptions(ctx, workflow.LocalActivityOptions{
			StartToCloseTimeout:    closingCleanupTimeout.StartToClose,
			ScheduleToCloseTimeout: closingCleanupTimeout.ScheduleToClose,
			RetryPolicy:            &temporal.RetryPolicy{MaximumAttempts: closingCleanupAttempts},
		})
		return Future[O]{workflow.ExecuteLocalActivity(ctx, fullActivityName, LocalActivityInput[I]{Value: i})}
	}
}
