// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflowexec

import "go.temporal.io/sdk/workflow"

const childStartGuardKey = "child-start-guard"

// WithChildStartGuard returns a context in which every child workflow start
// through this package first calls guard, and starts no child when guard
// returns an error. Contexts derived from it, including disconnected ones,
// keep the guard, so it also stops a start that was prepared before guard
// began to refuse. guard must not yield.
func WithChildStartGuard(ctx workflow.Context, guard func() error) workflow.Context {
	return workflow.WithValue(ctx, childStartGuardKey, guard)
}

// checkChildStart runs the guard of ctx, if it has one, immediately before a
// child start command is issued.
func checkChildStart(ctx workflow.Context) error {
	if guard, ok := ctx.Value(childStartGuardKey).(func() error); ok {
		return guard()
	}
	return nil
}
