// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package launchlayer

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestInstanceActions(t *testing.T) {
	m := newModule(workertest.NewRecordingWorker(), &client{})
	if _, ok := m.ToStarDict(nil, nil)["submit_operation"]; ok {
		t.Fatal("submit_operation should be internal")
	}
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule(ModuleName, m)))
	session, err := rt.LoadScript(&scriptrt.Script{Name: "actions.star", Contents: `
def submit():
    launchlayer.restart_instance("vm", "restart-1")
    launchlayer.restart_instance("host", "restart-2", reason="kernel hang")
    launchlayer.power_cycle_instance("host", "cycle-1", "unresponsive")

def missing_reason():
    launchlayer.power_cycle_instance("host", "cycle-2")
`})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		want    []submitArgs
		wantErr string
	}{
		{name: "submit", want: []submitArgs{
			{Operation: operationArgs{InstanceID: "vm", OperationID: "restart-1"}, Request: operationRequest{Action: "RESTART"}},
			{Operation: operationArgs{InstanceID: "host", OperationID: "restart-2"}, Request: operationRequest{Action: "RESTART", Reason: "kernel hang"}},
			{Operation: operationArgs{InstanceID: "host", OperationID: "cycle-1"}, Request: operationRequest{Action: "POWER_CYCLE", Reason: "unresponsive"}},
		}},
		{name: "missing_reason", wantErr: `missing required argument "reason"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn, err := session.GetGlobal(tc.name)
			if err != nil {
				t.Fatal(err)
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var got []submitArgs
			env.RegisterActivityWithOptions(func(_ context.Context, args submitArgs) (*Operation, error) {
				got = append(got, args)
				return &Operation{OperationID: args.Operation.OperationID, Status: "QUEUED"}, nil
			}, activity.RegisterOptions{Name: "launchlayer/submit_operation"})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				_, execErr := scriptrt.ExecuteFn(ctx, rt, fn.(*starlark.Function), nil)
				return execErr
			})
			err = env.GetWorkflowError()
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("workflow error = %v, want %q", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("submitted %+v, want %+v", got, tc.want)
			}
		})
	}
}
