// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"go.temporal.io/sdk/client"
)

type persistentTestModule struct {
	scriptrt.Module
	spec temporalutil.PersistentWorkflowSpec
}

func (m persistentTestModule) PersistentWorkflowSpecs() []temporalutil.PersistentWorkflowSpec {
	return []temporalutil.PersistentWorkflowSpec{m.spec}
}

type persistentTestClient struct {
	client.Client
	calls int
	err   error
}

func (c *persistentTestClient) ExecuteWorkflow(_ context.Context, options client.StartWorkflowOptions, _ any, _ ...any) (client.WorkflowRun, error) {
	c.calls++
	if options.ID != "shared" || options.TaskQueue != "main" {
		panic("unexpected persistent workflow destination")
	}
	return nil, c.err
}

func TestDynamicPersistentWorkflowsRequireExplicitOptIn(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		dynamic, registerOnly bool
		want                  int
	}{
		{name: "ordinary module"},
		{name: "registration only", dynamic: true, registerOnly: true},
		{name: "live opt in", dynamic: true, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &persistentTestClient{}
			p := collectDynamicPersistentWorkflows(map[string]scriptrt.Module{"example": persistentTestModule{spec: temporalutil.PersistentWorkflowSpec{WorkflowID: "shared", WorkflowName: "shared", StartOnDynamicLoad: tc.dynamic, RegisterOnly: tc.registerOnly}}})
			var wg sync.WaitGroup
			for range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					p.apply(t.Context(), c, "main", nil)
				}()
			}
			wg.Wait()
			if c.calls != tc.want {
				t.Fatalf("starts=%d want %d", c.calls, tc.want)
			}
		})
	}
}

func TestDynamicPersistentWorkflowStartupRetriesOnLaterAccess(t *testing.T) {
	c := &persistentTestClient{err: errors.New("Temporal unavailable")}
	p := collectDynamicPersistentWorkflows(map[string]scriptrt.Module{"example": persistentTestModule{spec: temporalutil.PersistentWorkflowSpec{WorkflowID: "shared", WorkflowName: "shared", StartOnDynamicLoad: true}}})
	p.apply(t.Context(), c, "main", nil)
	c.err = nil
	p.apply(t.Context(), c, "main", nil)
	p.apply(t.Context(), c, "main", nil)
	if c.calls != 2 {
		t.Fatalf("starts=%d want one failure and one success", c.calls)
	}
}
