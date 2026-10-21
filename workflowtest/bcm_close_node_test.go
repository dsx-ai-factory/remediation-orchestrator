// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowtest_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/bcmsim"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	"github.com/dsx-ai-factory/remediation-orchestrator/workflowtest"
)

func TestBCMCloseNodeThroughProductionMaestro(t *testing.T) {
	simulator := bcmsim.New()
	environment := workflowtest.New(t, simulator)

	const (
		scriptName   = "test_close_node.star"
		functionName = "test_close_node"
		node         = "node0001"
		message      = "maintenance requested"
	)
	workflowContext, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	workflow, err := environment.StartWorkflow(workflowContext, scriptName, functionName, map[string]any{
		"node":           node,
		"message":        message,
		"update_message": true,
	})
	if err != nil {
		t.Fatalf("start close-node workflow: %v", err)
	}
	if workflow.ID == "" {
		t.Fatal("workflow ID is empty")
	}

	observation, err := environment.AwaitWorkflow(workflowContext, scriptName, functionName, workflow)
	if err != nil {
		t.Fatalf("await close-node workflow: %v", err)
	}
	if observation.WorkflowID != workflow.ID {
		t.Fatalf("query workflow ID = %q, want %q", observation.WorkflowID, workflow.ID)
	}
	if observation.Status != "WORKFLOW_EXECUTION_STATUS_COMPLETED" {
		t.Fatalf("workflow status = %q, want WORKFLOW_EXECUTION_STATUS_COMPLETED", observation.Status)
	}
	if string(observation.QueryResult) != "true" {
		t.Fatalf("queryResult = %s, want true", observation.QueryResult)
	}

	expectedNode, err := simulator.GetNode(node)
	if err != nil {
		t.Fatalf("get simulator node: %v", err)
	}
	requests := environment.SimulatorRequests()
	if len(requests) != 2 {
		t.Fatalf("simulator requests = %d, want 2: %#v", len(requests), requests)
	}
	assertRPCRequest(t, requests[0], bcm.BcmDeviceService, bcm.BcmDeviceServiceGetNodeCall, []any{node})
	assertRPCRequest(t, requests[1], bcm.BcmStatusService, bcm.BcmStatusServiceCloseCall, []any{[]any{expectedNode.UUID}, message, true})

	closeCalls := simulator.GetCloseCalls()
	if len(closeCalls) != 1 {
		t.Fatalf("close calls = %d, want 1", len(closeCalls))
	}
	if !reflect.DeepEqual(closeCalls[0].DeviceUUIDs, []string{expectedNode.UUID}) {
		t.Fatalf("closed device UUIDs = %v, want [%s]", closeCalls[0].DeviceUUIDs, expectedNode.UUID)
	}
	if closeCalls[0].UserMessage != message {
		t.Fatalf("close message = %q, want %q", closeCalls[0].UserMessage, message)
	}
	if !closeCalls[0].UpdateMessage {
		t.Fatal("close updateMessage = false, want true")
	}

	status, err := simulator.GetNodeStatus(node)
	if err != nil {
		t.Fatalf("get simulator node status: %v", err)
	}
	if status.Status.Status != bcmsim.BcmNodeStatusClosed {
		t.Fatalf("node status = %q, want %q", status.Status.Status, bcmsim.BcmNodeStatusClosed)
	}

	t.Run("failed workflow reports terminal status", func(t *testing.T) {
		assertFailedWorkflowReportsTerminalStatus(t, environment)
	})
}

func assertFailedWorkflowReportsTerminalStatus(t *testing.T, environment *workflowtest.Environment) {
	t.Helper()
	workflowContext, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	workflow, err := environment.StartWorkflow(workflowContext, "test_close_node.star", "test_fail", map[string]any{})
	if err != nil {
		t.Fatalf("start failing workflow: %v", err)
	}

	_, err = environment.AwaitWorkflow(workflowContext, "test_close_node.star", "test_fail", workflow)
	if err == nil {
		t.Fatal("AwaitWorkflow() error = nil, want terminal workflow failure")
	}
	if !strings.Contains(err.Error(), "WORKFLOW_EXECUTION_STATUS_FAILED") {
		t.Fatalf("AwaitWorkflow() error = %q, want failed terminal status", err)
	}
	if strings.Contains(err.Error(), "before deadline") {
		t.Fatalf("AwaitWorkflow() waited for the deadline after terminal failure: %v", err)
	}
}

func assertRPCRequest(t *testing.T, request workflowtest.RecordedRequest, service, call string, arguments []any) {
	t.Helper()
	if request.Method != http.MethodPost || request.Path != "/json" {
		t.Fatalf("simulator request = %s %s, want POST /json", request.Method, request.Path)
	}
	var rpc struct {
		Service string `json:"service"`
		Call    string `json:"call"`
		Args    []any  `json:"args"`
	}
	if err := json.Unmarshal(request.Body, &rpc); err != nil {
		t.Fatalf("decode simulator request %q: %v", request.Body, err)
	}
	if rpc.Service != service || rpc.Call != call || !reflect.DeepEqual(rpc.Args, arguments) {
		t.Fatalf("simulator RPC = (%q, %q, %#v), want (%q, %q, %#v)", rpc.Service, rpc.Call, rpc.Args, service, call, arguments)
	}
}
