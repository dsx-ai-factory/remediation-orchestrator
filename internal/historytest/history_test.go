// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package historytest

import (
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"
)

func TestBuildAndReplay(t *testing.T) {
	b := New(t, "history-test", "history-test")
	b.Version("test-version", 1)
	b.SideEffect("recorded")
	b.Activity("test-activity", "input", "output")
	b.Timer(time.Minute)
	history := b.Build()
	if len(history.Events) != 19 {
		t.Fatalf("events = %d, want 19", len(history.Events))
	}
	Replay(t, history, "history-test", func(ctx workflow.Context) error {
		workflow.GetVersion(ctx, "test-version", workflow.DefaultVersion, 1)
		var value string
		if err := workflow.SideEffect(ctx, func(workflow.Context) any { t.Fatal("live side effect during replay"); return nil }).Get(&value); err != nil {
			return err
		}
		if value != "recorded" {
			t.Fatalf("side effect = %q, want recorded", value)
		}
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Hour})
		if err := workflow.ExecuteActivity(ctx, "test-activity", "input").Get(ctx, &value); err != nil {
			return err
		}
		if value != "output" {
			t.Fatalf("activity = %q, want output", value)
		}
		started := workflow.Now(ctx)
		if err := workflow.Sleep(ctx, time.Minute); err != nil {
			return err
		}
		if elapsed := workflow.Now(ctx).Sub(started); elapsed != time.Minute {
			t.Fatalf("replayed timer elapsed = %s, want %s", elapsed, time.Minute)
		}
		return nil
	})
}
