// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/google/uuid"
)

// TestSignalLifecycleThroughStarlark checks the real Temporal activities and
// durable store together; module unit tests separately check workflow dispatch.
func TestSignalLifecycleThroughStarlark(t *testing.T) {
	t.Parallel()
	const script = `
def register_query(kind):
    """Run the workflow.

    Args:
        kind: string, waiter kind
    Returns:
        dict: registration and matching metadata
    """
    name = signalstore.register(kind, metadata={"qa": "meta", "n": 1})
    rows = signalstore.query(kind)
    result = {"name": name, "count": len(rows), "matching": rows[0].signal_name == name, "metadata": rows[0].metadata}
    signalstore.cleanup(rows)
    return result
register_workflow(register_query)
def waiter(kind, timeout):
    """Run the workflow.

    Args:
        kind: string, waiter kind
        timeout: string, wait timeout
    Returns:
        string: delivered signal name
    """
    name = signalstore.register(kind, metadata={"role": "waiter"})
    signalstore.wait(name, timeout=timeout)
    return name
register_workflow(waiter)
def deliver(kind):
    """Run the workflow.

    Args:
        kind: string, waiter kind
    Returns:
        bool: delivery outcome
    """
    rows = signalstore.query(kind)
    delivered = signalstore.deliver(rows[0])
    signalstore.cleanup(rows)
    return delivered
register_workflow(deliver)
def cleanup(kind):
    """Run the workflow.

    Args:
        kind: string, waiter kind
    Returns:
        dict: durable counts around cleanup
    """
    rows = signalstore.query(kind)
    signalstore.cleanup(rows)
    return {"before": len(rows), "after": len(signalstore.query(kind))}
register_workflow(cleanup)
def query(kind):
    """Run the workflow.

    Args:
        kind: string, waiter kind
    Returns:
        int: matching waiter count
    """
    return len(signalstore.query(kind))
register_workflow(query)
`
	env := NewTestEnvironment(t, WithModuleConfig("signalstore", ""), WithScript("signal_lifecycle.star", script))
	ctx := t.Context()
	run := func(name, kind string, output any) error {
		wf, err := env.StartWorkflow("signal_lifecycle.star", name, map[string]any{"kind": kind}, nil)
		if err != nil {
			return err
		}
		if err := wf.Get(ctx, nil); err != nil {
			return err
		}
		return env.QueryWorkflow(wf.GetID(), wf.GetRunID(), name, output)
	}
	count := func(t *testing.T, kind string, want int) {
		t.Helper()
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.NewTimer(15 * time.Second)
		defer deadline.Stop()
		for {
			got, err := env.SignalStore.Count(ctx, signalstore.WithKind(kind))
			if err != nil {
				t.Fatal(err)
			}
			if got == want {
				return
			}
			select {
			case <-ticker.C:
			case <-deadline.C:
				t.Fatalf("kind %s has %d durable rows, want %d", kind, got, want)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	t.Run("registration_metadata", func(t *testing.T) {
		kind := uuid.NewString()
		var got struct {
			Name     string
			Count    int
			Matching bool
			Metadata map[string]any
		}
		if err := run("register_query", kind, &got); err != nil {
			t.Fatal(err)
		}
		if got.Name == "" || got.Count != 1 || !got.Matching || got.Metadata["qa"] != "meta" || got.Metadata["n"] != float64(1) {
			t.Fatalf("registration: %+v", got)
		}
		count(t, kind, 0)
	})
	for _, timedOut := range []bool{false, true} {
		t.Run(fmt.Sprintf("wait_timeout_%t", timedOut), func(t *testing.T) {
			kind := uuid.NewString()
			timeout := "1m"
			if timedOut {
				timeout = "2s"
			}
			wf, startErr := env.StartWorkflow("signal_lifecycle.star", "waiter", map[string]any{"kind": kind, "timeout": timeout}, nil)
			if startErr != nil {
				t.Fatal(startErr)
			}
			count(t, kind, 1)
			if !timedOut {
				var delivered bool
				if err := run("deliver", kind, &delivered); err != nil || !delivered {
					t.Fatalf("delivery=%v, %v", delivered, err)
				}
			}
			err := wf.Get(ctx, nil)
			if timedOut {
				if err == nil || !strings.Contains(err.Error(), "timed out") {
					t.Fatalf("timeout outcome=%v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			count(t, kind, 0)
		})
	}
	t.Run("stale_delivery", func(t *testing.T) {
		kind := uuid.NewString()
		if _, err := env.SignalStore.Create(ctx, kind, "missing-"+uuid.NewString(), uuid.NewString(), nil); err != nil {
			t.Fatal(err)
		}
		var delivered bool
		if err := run("deliver", kind, &delivered); err != nil || delivered {
			t.Fatalf("stale delivery=%v, %v", delivered, err)
		}
		count(t, kind, 0)
	})
	t.Run("cleanup_only_queried_kind", func(t *testing.T) {
		kind, other := uuid.NewString(), uuid.NewString()
		for i := 0; i < 3; i++ {
			if _, err := env.SignalStore.Create(ctx, kind, "missing", uuid.NewString(), map[string]any{"i": i}); err != nil {
				t.Fatal(err)
			}
		}
		foreign, err := env.SignalStore.Create(ctx, other, "missing", uuid.NewString(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := env.SignalStore.Remove(ctx, foreign); err != nil {
				t.Error(err)
			}
		}()
		var got struct{ Before, After int }
		if err := run("cleanup", kind, &got); err != nil {
			t.Fatal(err)
		}
		if got.Before != 3 || got.After != 0 {
			t.Fatalf("cleanup=%+v", got)
		}
		count(t, kind, 0)
		count(t, other, 1)
	})
	t.Run("query_limit", func(t *testing.T) {
		kind := uuid.NewString()
		for i := 0; i < 51; i++ {
			id, err := env.SignalStore.Create(ctx, kind, "missing", uuid.NewString(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := env.SignalStore.Remove(ctx, id); err != nil {
					t.Error(err)
				}
			}()
		}
		var result int
		err := run("query", kind, &result)
		if err == nil || !strings.Contains(err.Error(), "waiter limit of 50 exceeded") {
			t.Fatalf("51-waiter query=%d, %v", result, err)
		}
		count(t, kind, 51)
	})
}
