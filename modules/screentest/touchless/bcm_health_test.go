// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the BCM wrapper: the up-filter, lookup-failure judgment, and
// the outage-fails-the-tick rule
package touchless

import (
	"errors"
	"strings"
	"testing"

	"go.temporal.io/sdk/workflow"
)

type fakeBCMModule struct {
	statuses map[string]string
	failures map[string]string
	err      error
	calls    int
}

func (f *fakeBCMModule) GetNodeStatusesByHostname(_ workflow.Context, _ []string) (map[string]string, map[string]string, error) {
	f.calls++
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.statuses, f.failures, nil
}

func TestBCMHealthJudgesUnavailability(t *testing.T) {
	t.Parallel()
	fake := &fakeBCMModule{
		statuses: map[string]string{"n1": "UP", "n2": "DOWN", "n3": "CLOSED"},
		failures: map[string]string{"n4": "node not found in BCM"},
	}
	down, err := NewBCMHealth(fake).UnavailableNodes(nil, []string{"n1", "n2", "n3", "n4"})
	if err != nil {
		t.Fatalf("UnavailableNodes: %v", err)
	}
	if len(down) != 3 || down["n1"] != "" {
		t.Errorf("down = %v, want n2, n3, n4 and an untouched n1", down)
	}
	if down["n2"] != "BCM status is DOWN" || !strings.Contains(down["n4"], "cannot account") {
		t.Errorf("down = %v, want the manager's verdict worded per class", down)
	}
}

func TestBCMHealthOutageFailsTheRead(t *testing.T) {
	t.Parallel()
	fake := &fakeBCMModule{err: errors.New("manager unreachable")}
	if _, err := NewBCMHealth(fake).UnavailableNodes(nil, []string{"n1"}); err == nil {
		t.Error("a manager outage was judged per-node instead of failing the read")
	}
}

func TestBCMHealthSkipsEmptyCohorts(t *testing.T) {
	t.Parallel()
	fake := &fakeBCMModule{}
	if down, err := NewBCMHealth(fake).UnavailableNodes(nil, nil); err != nil || len(down) != 0 || fake.calls != 0 {
		t.Errorf("(%v, %v, %d calls), want a no-op without a read", down, err, fake.calls)
	}
}

func TestAllClearBCMVouchesForEverything(t *testing.T) {
	t.Parallel()
	if down, err := AllClearBCM().UnavailableNodes(nil, []string{"n1"}); err != nil || len(down) != 0 {
		t.Errorf("(%v, %v), want the managerless stand-in all clear", down, err)
	}
}
