// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// builtinsPrintActivity is the activity a script's print runs, so the
// engine's lines land in the same Temporal UI view as a script's
const builtinsPrintActivity = "builtins/print"

// printActivityArgs mirrors the print activity's input by field name: the
// payload is JSON, so a renamed field would print empty lines without error
type printActivityArgs struct {
	Message string
}

type activityPrinter struct{}

var _ PrinterCapability = activityPrinter{}

// Print keeps the print activity's 5s start-to-close. The retry bound is
// the one difference: unlimited retries on a stuck print would stall the
// tick the print only describes
func (activityPrinter) Print(ctx workflow.Context, message string) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout:    5 * time.Second,
		ScheduleToCloseTimeout: 30 * time.Second,
		RetryPolicy:            &temporal.RetryPolicy{InitialInterval: time.Second, MaximumAttempts: 3},
	})
	return workflow.ExecuteActivity(ctx, builtinsPrintActivity, printActivityArgs{Message: message}).Get(ctx, nil)
}
