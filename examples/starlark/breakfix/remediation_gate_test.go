// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfix

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kv"
)

const retryGateFailure = "ExampleValidationHeld"

type validationGate struct {
	mu           sync.Mutex
	workflowID   string
	runID        string
	armed        bool
	activityName string
	activityID   string
	retry        bool
	entered      chan struct{}
	released     chan struct{}
	enterOnce    sync.Once
	releaseOnce  sync.Once
}

func startAtValidation(t *testing.T, activityName string, retry bool) (*remediationFixture, *validationGate, client.WorkflowRun) {
	t.Helper()
	gate := &validationGate{activityName: activityName, retry: retry, entered: make(chan struct{}), released: make(chan struct{})}
	t.Cleanup(gate.release)
	f := newRemediationFixture(t, fixtureOptions{turns: repairTurns(true), hook: gate.hook})
	f.submit(t)
	run := f.remediate(t)
	if retry {
		gate.waitRetry(t, f, run)
	} else {
		gate.wait(t, run)
	}
	if err := checkRecordedRepair(f.history(t, run), exampleHost); err != nil {
		t.Fatal(err)
	}
	return f, gate, run
}

func (g *validationGate) match(ctx context.Context, name string, args []any) (bool, error) {
	info := activity.GetInfo(ctx)
	g.mu.Lock()
	defer g.mu.Unlock()
	if name == "kv/set" && len(args) == 1 {
		data, err := json.Marshal(args[0])
		if err != nil {
			return false, err
		}
		var set kv.SetArgs
		if err := json.Unmarshal(data, &set); err != nil {
			return false, err
		}
		var value map[string]any
		if err := json.Unmarshal(set.Value, &value); err != nil {
			return false, err
		}
		if set.Collection == exampleCollection && set.Key == exampleHost && value["agent_choice"] == "RETURN_TO_SERVICE" && value["remediation_applied"] == true {
			g.workflowID, g.runID, g.armed = info.WorkflowExecution.ID, info.WorkflowExecution.RunID, true
		}
	}
	if !g.armed || name != g.activityName || info.WorkflowExecution.ID != g.workflowID || info.WorkflowExecution.RunID != g.runID {
		return false, nil
	}
	if g.activityID != "" && g.activityID != info.ActivityID {
		return false, nil
	}
	g.activityID = info.ActivityID
	return true, nil
}

func (g *validationGate) hook(ctx context.Context, name string, _ int32, args []any) error {
	matched, err := g.match(ctx, name, args)
	if err != nil || !matched {
		return err
	}
	g.enterOnce.Do(func() { close(g.entered) })
	select {
	case <-g.released:
		return nil
	default:
	}
	if g.retry {
		return temporal.NewApplicationErrorWithOptions("validation held for worker replacement", retryGateFailure, temporal.ApplicationErrorOptions{NextRetryDelay: time.Second})
	}
	// A non-heartbeating activity may not learn about workflow cancellation
	// until after its read finishes, so the test releases it explicitly.
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case <-g.released:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return temporal.NewNonRetryableApplicationError("validation gate timed out", "ExampleGateTimeout", nil)
	}
}

func (g *validationGate) release() { g.releaseOnce.Do(func() { close(g.released) }) }

func (g *validationGate) wait(t *testing.T, run client.WorkflowRun) {
	t.Helper()
	t.Cleanup(g.release)
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case <-g.entered:
	case <-timer.C:
		t.Fatal("workflow did not reach validation gate")
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if run.GetID() != g.workflowID || run.GetRunID() != g.runID {
		t.Fatal("validation gate selected another workflow run")
	}
}

func (g *validationGate) waitRetry(t *testing.T, f *remediationFixture, run client.WorkflowRun) {
	t.Helper()
	g.wait(t, run)
	eventually(t, "retryable validation activity", func() (bool, error) {
		description, err := f.env.TemporalService.GetClient().DescribeWorkflowExecution(f.env.Context(), run.GetID(), run.GetRunID())
		if err != nil {
			return false, err
		}
		for _, pending := range description.PendingActivities {
			if pending.ActivityType.GetName() == g.activityName && pending.LastFailure.GetApplicationFailureInfo().GetType() == retryGateFailure {
				return true, nil
			}
		}
		return false, fmt.Errorf("matching validation retry not recorded")
	})
}
