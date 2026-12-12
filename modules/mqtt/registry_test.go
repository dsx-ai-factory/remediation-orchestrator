// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflow "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestMQTTTopicMatch(t *testing.T) {
	tests := []struct {
		pattern string
		topic   string
		want    bool
	}{
		{"sensors/temp", "sensors/temp", true},
		{"sensors/+/temp", "sensors/room1/temp", true},
		{"sensors/+/temp", "sensors/room2/temp", true},
		{"sensors/+/temp", "sensors/temp", false},
		{"sensors/+/temp", "sensors/room1/humidity", false},
		{"sensors/#", "sensors/temp", true},
		{"sensors/#", "sensors/room1/temp", true},
		{"sensors/#", "sensors", true},
		{"sensors/#", "other/temp", false},
		{"#", "anything/at/all", true},
		{"#", "single", true},
		{"+/+/temp", "a/b/temp", true},
		{"+/+/temp", "a/b/c", false},
		{"exact", "exact", true},
		{"exact", "other", false},
		{"a/b/c", "a/b", false},
		{"a/b", "a/b/c", false},
		{"a/+/#", "a/b/c/d", true},
		{"a/+/#", "a/b", true},
	}

	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s_%s", tt.pattern, tt.topic), func(t *testing.T) {
			got := mqttTopicMatch(tt.pattern, tt.topic)
			if got != tt.want {
				t.Errorf("mqttTopicMatch(%q, %q) = %v, want %v", tt.pattern, tt.topic, got, tt.want)
			}
		})
	}
}

func newTestRegistry(t *testing.T, mqttClient *mockMQTTClient, tc *mockTemporalClient, sc *mockSignalstoreClient) *topicRegistry {
	t.Helper()
	var ssc signalstore.Client
	if sc != nil {
		ssc = sc
	}
	r, err := newTopicRegistry(mqttClient, tc, ssc, slogt.New(t))
	if err != nil {
		t.Fatalf("newTopicRegistry() error = %v", err)
	}
	if mqttClient != nil {
		mqttClient.defaultHandler = r.messageHandler
	}
	return r
}

func TestRegistryRegisterDeregister(t *testing.T) {
	mqtt := newMockMQTTClient()
	tc := &mockTemporalClient{}
	r := newTestRegistry(t, mqtt, tc, nil)

	if err := r.register("/test/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	if !slices.Contains(mqtt.subscribedTopics(), "/test/topic") {
		t.Error("expected Paho Subscribe to be called for /test/topic")
	}

	r.deregister("sig-1")

	unsubs := mqtt.unsubscribedTopics()
	if len(unsubs) == 0 || unsubs[0] != "/test/topic" {
		t.Error("expected Paho Unsubscribe to be called for /test/topic")
	}
}

func TestRegistryRegisterIdempotent(t *testing.T) {
	mqtt := newMockMQTTClient()
	tc := &mockTemporalClient{}
	r := newTestRegistry(t, mqtt, tc, nil)

	if err := r.register("/test/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("first register failed: %v", err)
	}
	if err := r.register("/test/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("second register failed: %v", err)
	}

	if got := r.subscriberCount("/test/topic"); got != 1 {
		t.Errorf("expected 1 subscriber, got %d", got)
	}
}

func TestRegistryRegisterNilClient(t *testing.T) {
	tc := &mockTemporalClient{}
	r, registryErr := newTopicRegistry(nil, tc, nil, slogt.New(t))
	if registryErr != nil {
		t.Fatalf("newTopicRegistry() error = %v", registryErr)
	}

	if err := r.register("/test/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register with nil client failed: %v", err)
	}

	if got := r.subscriberCount("/test/topic"); got != 1 {
		t.Errorf("expected 1 subscriber in subs map, got %d", got)
	}

	mqtt := newMockMQTTClient()
	r.setClient(mqtt)
	r.resubscribeAll()

	if !slices.Contains(mqtt.subscribedTopics(), "/test/topic") {
		t.Error("expected Paho Subscribe after setClient + resubscribeAll")
	}
	if mqtt.subscriptions["/test/topic"] != nil {
		t.Fatal("expected /test/topic resubscribe callback to use default handler")
	}
}

func TestRegistryRegisterSubscribeFails(t *testing.T) {
	mqttClient := newMockMQTTClient()
	mqttClient.subscribeErr = fmt.Errorf("ACL denied")
	tc := &mockTemporalClient{}
	r := newTestRegistry(t, mqttClient, tc, nil)

	err := r.register("/test/topic", "wf-1", "run-1", "sig-1")
	if err == nil {
		t.Fatal("expected error from register when Subscribe fails")
	}
	if r.subscriberCount("/test/topic") != 0 {
		t.Error("expected subs map to be rolled back after Subscribe failure")
	}
}

func TestRegistryMultipleSubscribersSameTopic(t *testing.T) {
	mqtt := newMockMQTTClient()
	tc := &mockTemporalClient{}
	r := newTestRegistry(t, mqtt, tc, nil)

	if err := r.register("/test/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("first register failed: %v", err)
	}
	if err := r.register("/test/topic", "wf-2", "run-2", "sig-2"); err != nil {
		t.Fatalf("second register failed: %v", err)
	}

	if got := r.subscriberCount("/test/topic"); got != 2 {
		t.Errorf("expected 2 subscribers, got %d", got)
	}

	r.deregister("sig-1")

	if len(mqtt.unsubscribedTopics()) != 0 {
		t.Error("should not unsubscribe from Paho when other subscribers remain")
	}
}

func TestRegistryMessageFanOut(t *testing.T) {
	mqtt := newMockMQTTClient()
	var signaled []string
	tc := &mockTemporalClient{
		SignalWorkflowFunc: func(_ context.Context, workflowID, _, signalName string, _ interface{}) error {
			signaled = append(signaled, workflowID+":"+signalName)
			return nil
		},
	}
	r := newTestRegistry(t, mqtt, tc, nil)

	if err := r.register("/test/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("first register failed: %v", err)
	}
	if err := r.register("/test/topic", "wf-2", "run-2", "sig-2"); err != nil {
		t.Fatalf("second register failed: %v", err)
	}
	if mqtt.subscriptions["/test/topic"] != nil {
		t.Fatal("expected /test/topic callback to use default handler")
	}

	mqtt.simulateMessage("/test/topic", "hello")

	if len(signaled) != 2 {
		t.Fatalf("expected 2 signals, got %d: %v", len(signaled), signaled)
	}
}

func TestRegistryMessageWildcardMatch(t *testing.T) {
	mqtt := newMockMQTTClient()
	var signaled []string
	tc := &mockTemporalClient{
		SignalWorkflowFunc: func(_ context.Context, workflowID, _, signalName string, _ interface{}) error {
			signaled = append(signaled, workflowID)
			return nil
		},
	}
	r := newTestRegistry(t, mqtt, tc, nil)

	if err := r.register("sensors/+/temp", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	mqtt.simulateMessage("sensors/room1/temp", "25.5")

	if len(signaled) != 1 || signaled[0] != "wf-1" {
		t.Fatalf("expected signal to wf-1, got %v", signaled)
	}
}

func TestRegistryOverlappingWildcardsDeliverOncePerSubscriber(t *testing.T) {
	mqtt := newMockMQTTClient()
	var signaled []string
	tc := &mockTemporalClient{
		SignalWorkflowFunc: func(_ context.Context, workflowID, _, signalName string, _ interface{}) error {
			signaled = append(signaled, workflowID+":"+signalName)
			return nil
		},
	}
	r := newTestRegistry(t, mqtt, tc, nil)

	if err := r.register("sensors/#", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register sensors/# failed: %v", err)
	}
	if err := r.register("sensors/+/temp", "wf-2", "run-2", "sig-2"); err != nil {
		t.Fatalf("register sensors/+/temp failed: %v", err)
	}

	mqtt.simulateMessage("sensors/room1/temp", "25.5")

	if len(signaled) != 2 {
		t.Fatalf("expected 2 signals, got %d: %v", len(signaled), signaled)
	}
	if !slices.Contains(signaled, "wf-1:sig-1") {
		t.Fatalf("expected sensors/# subscriber to be signaled, got %v", signaled)
	}
	if !slices.Contains(signaled, "wf-2:sig-2") {
		t.Fatalf("expected sensors/+/temp subscriber to be signaled, got %v", signaled)
	}
}

func TestRegistryDeadSubscriberCleanup(t *testing.T) {
	mqtt := newMockMQTTClient()
	sc := &mockSignalstoreClient{}
	tc := &mockTemporalClient{
		SignalWorkflowFunc: func(context.Context, string, string, string, interface{}) error {
			return &serviceerror.NotFound{}
		},
	}
	r := newTestRegistry(t, mqtt, tc, sc)

	if err := r.register("/test/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mqtt.simulateMessage("/test/topic", "hello")

	if r.subscriberCount("/test/topic") != 0 {
		t.Error("expected dead subscriber to be deregistered")
	}

	if len(sc.removed) != 1 || sc.removed[0] != "sig-1" {
		t.Errorf("expected signalstore Remove for sig-1, got %v", sc.removed)
	}
}

func TestRegistryDeadSubscriberCleanupNilSignalstore(t *testing.T) {
	mqtt := newMockMQTTClient()
	tc := &mockTemporalClient{
		SignalWorkflowFunc: func(context.Context, string, string, string, interface{}) error {
			return &serviceerror.NotFound{}
		},
	}
	r := newTestRegistry(t, mqtt, tc, nil)

	if err := r.register("/test/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mqtt.simulateMessage("/test/topic", "hello")

	if r.subscriberCount("/test/topic") != 0 {
		t.Error("expected dead subscriber to be deregistered")
	}
}

func TestRegistryTransientErrorKeepsSubscriber(t *testing.T) {
	mqtt := newMockMQTTClient()
	sc := &mockSignalstoreClient{}
	tc := &mockTemporalClient{
		SignalWorkflowFunc: func(context.Context, string, string, string, interface{}) error {
			return fmt.Errorf("temporary network error")
		},
	}
	r := newTestRegistry(t, mqtt, tc, sc)

	if err := r.register("/test/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register failed: %v", err)
	}
	mqtt.simulateMessage("/test/topic", "hello")

	if r.subscriberCount("/test/topic") != 1 {
		t.Error("transient error should not deregister subscriber")
	}

	if len(sc.removed) != 0 {
		t.Error("transient error should not remove from signalstore")
	}
}

func TestRegistryRebuildFromStore(t *testing.T) {
	unavailableErr := serviceerror.NewUnavailable("temporal unavailable")
	removeErr := errors.New("signalstore unavailable")
	tests := []struct {
		name            string
		workflowStatus  enums.WorkflowExecutionStatus
		describeErr     error
		removeErr       error
		wantErr         error
		wantSubscribers int
		wantRemoved     bool
	}{
		{
			name:            "running workflow is restored",
			workflowStatus:  enums.WORKFLOW_EXECUTION_STATUS_RUNNING,
			wantSubscribers: 1,
			wantRemoved:     false,
		},
		{
			name:            "completed workflow is pruned",
			workflowStatus:  enums.WORKFLOW_EXECUTION_STATUS_COMPLETED,
			wantSubscribers: 0,
			wantRemoved:     true,
		},
		{
			name:        "missing workflow is pruned",
			describeErr: serviceerror.NewNotFound("workflow history expired"),
			wantRemoved: true,
		},
		{
			name:        "wrapped missing workflow is pruned",
			describeErr: fmt.Errorf("describe execution: %w", serviceerror.NewNotFound("workflow history expired")),
			wantRemoved: true,
		},
		{
			name:        "transient describe failure preserves signal",
			describeErr: unavailableErr,
			wantErr:     unavailableErr,
		},
		{
			name:        "missing workflow cleanup failure is returned",
			describeErr: serviceerror.NewNotFound("workflow history expired"),
			removeErr:   removeErr,
			wantErr:     removeErr,
			wantRemoved: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mqttClient := newMockMQTTClient()
			sigID := uuid.New()
			topic := "/test/" + tt.name
			sc := &mockSignalstoreClient{
				removeErr: tt.removeErr,
				signals: []signalstore.Signal{
					{
						ID:         sigID,
						Kind:       signalKind,
						WorkflowID: "wf-1",
						RunID:      "run-1",
						Metadata:   map[string]any{"topic": topic},
					},
				},
			}

			var describeCalls atomic.Int32
			tc := &mockTemporalClient{
				DescribeWorkflowExecutionFunc: func(_ context.Context, _, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
					describeCalls.Add(1)
					if tt.describeErr != nil {
						return nil, tt.describeErr
					}
					return &workflowservice.DescribeWorkflowExecutionResponse{
						WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{
							Status: tt.workflowStatus,
						},
					}, nil
				},
			}
			r := newTestRegistry(t, mqttClient, tc, sc)

			if err := r.rebuildFromStore(context.Background()); !errors.Is(err, tt.wantErr) {
				t.Fatalf("rebuildFromStore error = %v, want %v", err, tt.wantErr)
			}

			if describeCalls.Load() != 1 {
				t.Errorf("expected 1 DescribeWorkflowExecution call, got %d", describeCalls.Load())
			}

			if got := r.subscriberCount(topic); got != tt.wantSubscribers {
				t.Errorf("expected %d subscribers, got %d", tt.wantSubscribers, got)
			}

			if tt.wantRemoved {
				if len(sc.removed) != 1 || sc.removed[0] != sigID.String() {
					t.Errorf("expected stale signal to be removed, got %v", sc.removed)
				}
			} else if len(sc.removed) != 0 {
				t.Errorf("expected no signals removed, got %v", sc.removed)
			}
		})
	}
}

func TestRegistryRebuildFromStoreNilSignalstore(t *testing.T) {
	r := newTestRegistry(t, newMockMQTTClient(), &mockTemporalClient{}, nil)

	err := r.rebuildFromStore(context.Background())
	if err == nil {
		t.Fatal("rebuildFromStore error = nil, want error")
	}
	if !strings.Contains(err.Error(), "mqtt signalstore client is nil") {
		t.Fatalf("rebuildFromStore error = %q, want nil signalstore error", err.Error())
	}
}

func TestRegistryRebuildFromStoreReturnsRegisterErrors(t *testing.T) {
	mqttClient := newMockMQTTClient()
	mqttClient.subscribeErr = fmt.Errorf("ACL denied")
	sigID := uuid.New()
	topic := "/test/register-error"
	sc := &mockSignalstoreClient{
		signals: []signalstore.Signal{
			{
				ID:         sigID,
				Kind:       signalKind,
				WorkflowID: "wf-1",
				RunID:      "run-1",
				Metadata:   map[string]any{"topic": topic},
			},
		},
	}
	tc := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(_ context.Context, _, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			return &workflowservice.DescribeWorkflowExecutionResponse{
				WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{
					Status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING,
				},
			}, nil
		},
	}
	r := newTestRegistry(t, mqttClient, tc, sc)

	err := r.rebuildFromStore(context.Background())
	if err == nil {
		t.Fatal("rebuildFromStore error = nil, want register error")
	}
	if !strings.Contains(err.Error(), "restore MQTT subscription") {
		t.Fatalf("rebuildFromStore error = %q, want restore context", err.Error())
	}
	if !strings.Contains(err.Error(), "ACL denied") {
		t.Fatalf("rebuildFromStore error = %q, want subscribe failure", err.Error())
	}
	if got := r.subscriberCount(topic); got != 0 {
		t.Errorf("expected failed restore to leave 0 subscribers, got %d", got)
	}
}

func TestRegistryStableSignalNoChurn(t *testing.T) {
	mqtt := newMockMQTTClient()
	var signaled int
	tc := &mockTemporalClient{
		SignalWorkflowFunc: func(context.Context, string, string, string, interface{}) error {
			signaled++
			return nil
		},
	}
	r := newTestRegistry(t, mqtt, tc, nil)

	if err := r.register("/burst/topic", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register failed: %v", err)
	}

	const n = 50
	for i := 0; i < n; i++ {
		mqtt.simulateMessage("/burst/topic", fmt.Sprintf("msg-%d", i))
	}

	if mqtt.subscribeCalls != 1 {
		t.Errorf("expected exactly 1 Subscribe call, got %d", mqtt.subscribeCalls)
	}
	if len(mqtt.unsubscribedTopics()) != 0 {
		t.Errorf("expected no unsubscribes during the burst, got %v", mqtt.unsubscribedTopics())
	}
	if signaled != n {
		t.Errorf("expected %d signals delivered, got %d", n, signaled)
	}
}

func TestRegistryDeregisterWorkflow(t *testing.T) {
	mqtt := newMockMQTTClient()
	tc := &mockTemporalClient{}
	r := newTestRegistry(t, mqtt, tc, nil)

	if err := r.register("/topic/a", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register /topic/a wf-1 failed: %v", err)
	}
	if err := r.register("/topic/b", "wf-1", "run-1", "sig-2"); err != nil {
		t.Fatalf("register /topic/b wf-1 failed: %v", err)
	}
	if err := r.register("/topic/a", "wf-2", "run-2", "sig-3"); err != nil {
		t.Fatalf("register /topic/a wf-2 failed: %v", err)
	}

	r.deregisterWorkflow("wf-1", "run-1")

	if got := r.subscriberCount("/topic/b"); got != 0 {
		t.Errorf("expected /topic/b to have 0 subscribers, got %d", got)
	}
	if !slices.Contains(mqtt.unsubscribedTopics(), "/topic/b") {
		t.Errorf("expected unsubscribe from /topic/b, got %v", mqtt.unsubscribedTopics())
	}

	if got := r.subscriberCount("/topic/a"); got != 1 {
		t.Errorf("expected /topic/a to have 1 subscriber, got %d", got)
	}
	if slices.Contains(mqtt.unsubscribedTopics(), "/topic/a") {
		t.Errorf("did not expect unsubscribe from /topic/a, got %v", mqtt.unsubscribedTopics())
	}
}

func TestRegistryResubscribeAll(t *testing.T) {
	mqttClient := newMockMQTTClient()
	tc := &mockTemporalClient{}
	r := newTestRegistry(t, mqttClient, tc, nil)

	if err := r.register("/sensors/temp", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register /sensors/temp failed: %v", err)
	}
	if err := r.register("/devices/status", "wf-2", "run-2", "sig-2"); err != nil {
		t.Fatalf("register /devices/status failed: %v", err)
	}

	mqttClient.subscriptions = make(map[string]pahomqtt.MessageHandler)

	r.resubscribeAll()

	topics := mqttClient.subscribedTopics()
	if len(topics) != 2 {
		t.Fatalf("expected 2 resubscriptions, got %d", len(topics))
	}
	if !slices.Contains(topics, "/sensors/temp") {
		t.Error("expected /sensors/temp to be resubscribed")
	}
	if !slices.Contains(topics, "/devices/status") {
		t.Error("expected /devices/status to be resubscribed")
	}
	if mqttClient.subscriptions["/sensors/temp"] != nil {
		t.Fatal("expected /sensors/temp resubscribe callback to use default handler")
	}
	if mqttClient.subscriptions["/devices/status"] != nil {
		t.Fatal("expected /devices/status resubscribe callback to use default handler")
	}
}

func TestMachineStateWorkflowIDDistinguishesScriptAndCallback(t *testing.T) {
	const incidentKey = "host-1:component-1:2026-09-18T09:59:00Z"
	first := machineStateWorkflowID("a_b.star", "c", incidentKey)
	second := machineStateWorkflowID("a.star", "b_c", incidentKey)
	if first == second {
		t.Fatalf("distinct script/callback pairs have the same workflow ID: %q", first)
	}
	if got := machineStateWorkflowID("a_b.star", "c", incidentKey); got != first {
		t.Errorf("first workflow ID changed between calls: %q != %q", got, first)
	}
	if got := machineStateWorkflowID("a.star", "b_c", incidentKey); got != second {
		t.Errorf("second workflow ID changed between calls: %q != %q", got, second)
	}
}

func TestRegistryMachineStateStartsOneWorkflowPerIncident(t *testing.T) {
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)

	var requests []core.WorkflowExecutionRequest
	r.configureMachineStateStarter("task-queue", func(_ context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		requests = append(requests, req)
		return nil, nil
	})
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints() error = %v", err)
	}

	mqttClient.simulateMessage("NICO/v1/machine/host-1/state", `{
		"machine_id":"host-1",
		"timestamp":"2026-09-18T10:00:00Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"component-1",
			"details":{"failed_at":"2026-09-18T09:59:00Z","source":"state-machine"},
			"retry_count":0
		}
	}`)
	mqttClient.simulateMessage("NICO/v1/machine/host-1/state", `{
		"machine_id":"host-1",
		"timestamp":"2026-09-18T10:01:00Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"component-1",
			"details":{"failed_at":"2026-09-18T09:59:00Z","source":"state-machine"},
			"retry_count":1
		}
	}`)

	if len(requests) != 2 {
		t.Fatalf("executeWorkflow calls = %d, want 2", len(requests))
	}
	if requests[0].WorkflowID != requests[1].WorkflowID {
		t.Fatalf("duplicate incident workflow IDs differ: %q != %q", requests[0].WorkflowID, requests[1].WorkflowID)
	}
	if !requests[0].BoundHistory || !requests[1].BoundHistory {
		t.Fatal("machine-state incidents must opt into history protection")
	}
	if requests[0].TaskQueue != "task-queue" {
		t.Fatalf("TaskQueue = %q, want task-queue", requests[0].TaskQueue)
	}
	if requests[0].ScriptName != "repair.star" {
		t.Fatalf("ScriptName = %q, want repair.star", requests[0].ScriptName)
	}
	var opts core.ExecuteWorkflowOptions
	for _, option := range requests[0].Options {
		option(&opts)
	}
	if !opts.GlobalDedupe {
		t.Error("GlobalDedupe = false, want true")
	}
	if opts.WorkflowIDReusePolicy != enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE {
		t.Errorf("WorkflowIDReusePolicy = %v, want REJECT_DUPLICATE", opts.WorkflowIDReusePolicy)
	}
	if opts.WorkflowIDConflictPolicy != enums.WORKFLOW_ID_CONFLICT_POLICY_FAIL {
		t.Errorf("WorkflowIDConflictPolicy = %v, want FAIL", opts.WorkflowIDConflictPolicy)
	}
}

func TestRegistryMachineStateRedeliveryAfterCompletedRunIsDeduplicated(t *testing.T) {
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)

	completed := make(map[string]struct{})
	var starts int
	r.configureMachineStateStarter("task-queue", func(_ context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		var opts core.ExecuteWorkflowOptions
		for _, option := range req.Options {
			option(&opts)
		}
		if opts.WorkflowIDReusePolicy != enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE {
			t.Fatalf("WorkflowIDReusePolicy = %v, want REJECT_DUPLICATE", opts.WorkflowIDReusePolicy)
		}
		if _, exists := completed[req.WorkflowID]; exists {
			return nil, fmt.Errorf("completed workflow: %w", core.ErrWorkflowAlreadyExists)
		}
		completed[req.WorkflowID] = struct{}{}
		starts++
		return nil, nil
	})
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints() error = %v", err)
	}

	payload := `{
		"machine_id":"host-1",
		"timestamp":"2026-09-18T10:00:00Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"component-1",
			"details":{"failed_at":"2026-09-18T09:59:00Z","source":"state-machine"}
		}
	}`
	first := mqttClient.simulateMessage("NICO/v1/machine/host-1/state", payload)
	redelivery := mqttClient.simulateMessage("NICO/v1/machine/host-1/state", payload)

	if starts != 1 {
		t.Fatalf("completed workflow starts = %d, want 1", starts)
	}
	if !first.isAcknowledged() || !redelivery.isAcknowledged() {
		t.Fatal("successful and duplicate deliveries must both be acknowledged")
	}
}

func TestRegistryMachineStateDispatchRetriesWithoutReconnect(t *testing.T) {
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)

	var calls int
	r.configureMachineStateStarter("task-queue", func(_ context.Context, _ core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		calls++
		if calls == 1 {
			return nil, fmt.Errorf("temporal unavailable")
		}
		return nil, nil
	})
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints() error = %v", err)
	}

	payload := `{
		"machine_id":"host-1",
		"timestamp":"2026-09-18T10:00:00Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"component-1",
			"details":{"failed_at":"2026-09-18T09:59:00Z","source":"state-machine"}
		}
	}`
	message := mqttClient.simulateMessage("NICO/v1/machine/host-1/state", payload)

	if !message.isAcknowledged() {
		t.Fatal("message was not acknowledged after successful in-connection retry")
	}
	if calls != 2 {
		t.Fatalf("executeWorkflow calls = %d, want 2", calls)
	}
}

func TestRegistryMachineStateDispatchExhaustsRetriesWithoutAck(t *testing.T) {
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)

	var calls int
	r.configureMachineStateStarter("task-queue", func(_ context.Context, _ core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		calls++
		return nil, fmt.Errorf("temporal unavailable")
	})
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints() error = %v", err)
	}

	message := mqttClient.simulateMessage("NICO/v1/machine/host-1/state", `{
		"machine_id":"host-1",
		"timestamp":"2026-09-18T10:00:00Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"component-1",
			"details":{"failed_at":"2026-09-18T09:59:00Z","source":"state-machine"}
		}
	}`)
	if message.isAcknowledged() {
		t.Fatal("message was acknowledged after all dispatch attempts failed")
	}
	if calls != 1+len(machineStateDispatchRetryDelays) {
		t.Fatalf("executeWorkflow calls = %d, want %d", calls, 1+len(machineStateDispatchRetryDelays))
	}
}

func TestRegistryMachineStateRetryTreatsAlreadyExistingWorkflowAsSuccess(t *testing.T) {
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)

	var calls int
	r.configureMachineStateStarter("task-queue", func(_ context.Context, _ core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		calls++
		if calls == 1 {
			return nil, fmt.Errorf("temporal response unavailable")
		}
		return nil, fmt.Errorf("workflow started on first attempt: %w", core.ErrWorkflowAlreadyExists)
	})
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints() error = %v", err)
	}

	message := mqttClient.simulateMessage("NICO/v1/machine/host-1/state", `{
		"machine_id":"host-1",
		"timestamp":"2026-09-18T10:00:00Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"component-1",
			"details":{"failed_at":"2026-09-18T09:59:00Z","source":"state-machine"}
		}
	}`)
	if !message.isAcknowledged() || calls != 2 {
		t.Fatalf("message acknowledged=%t, executeWorkflow calls=%d; want true and 2", message.isAcknowledged(), calls)
	}
}

func TestRegistryMachineStatePreservesSubscriptionTenantContext(t *testing.T) {
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)

	const tenantUUID = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	var gotTenantUUID string
	var gotContextErr error
	r.configureMachineStateStarter("task-queue", func(ctx context.Context, _ core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		gotTenantUUID = tenantcontext.ExecutionTenantIdentityFromContext(ctx).TenantUUID
		gotContextErr = ctx.Err()
		return nil, nil
	})
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	subscriptionContext, cancel := context.WithCancel(tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID))
	if err := r.refreshMachineStateEntrypoints(subscriptionContext, []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints() error = %v", err)
	}
	cancel()

	mqttClient.simulateMessage("NICO/v1/machine/host-1/state", `{
		"machine_id":"host-1",
		"timestamp":"2026-09-18T10:00:00Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"component-1",
			"details":{"failed_at":"2026-09-18T09:59:00Z","source":"state-machine"}
		}
	}`)

	if gotTenantUUID != tenantUUID {
		t.Fatalf("dispatch tenant UUID = %q, want %q", gotTenantUUID, tenantUUID)
	}
	if gotContextErr != nil {
		t.Fatalf("dispatch context inherited cancellation: %v", gotContextErr)
	}
}

func TestRegistryMachineStateIgnoresNonFailureState(t *testing.T) {
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)

	var calls int
	r.configureMachineStateStarter("task-queue", func(_ context.Context, _ core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		calls++
		return nil, nil
	})
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints() error = %v", err)
	}

	mqttClient.simulateMessage("NICO/v1/machine/host-1/state", `{
		"machine_id":"host-1",
		"timestamp":"2026-09-18T10:00:00Z",
		"managed_host_state":{"state":"future-state","machine_id":"component-1"}
	}`)

	if calls != 0 {
		t.Fatalf("executeWorkflow calls = %d, want 0", calls)
	}
}

func TestRegistryMachineStateRejectsTopicPayloadMismatch(t *testing.T) {
	r := newTestRegistry(t, nil, &mockTemporalClient{}, nil)
	r.configureMachineStateStarter("task-queue", func(_ context.Context, _ core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		return nil, nil
	})
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")

	err := r.startMachineStateWorkflow(
		context.Background(),
		machineStateSubscription{entrypoint: entrypoint},
		"NICO/v1/machine/host-from-topic/state",
		[]byte(`{
			"machine_id":"host-from-payload",
			"timestamp":"2026-09-18T10:00:00Z",
			"managed_host_state":{
				"state":"failed",
				"machine_id":"component-1",
				"details":{"failed_at":"2026-09-18T09:59:00Z"}
			}
		}`),
	)
	if err == nil || !strings.Contains(err.Error(), "topic identifies") {
		t.Fatalf("startMachineStateWorkflow() error = %v, want topic mismatch", err)
	}
}

func TestRegistryMachineStateDuplicateIsIgnored(t *testing.T) {
	r := newTestRegistry(t, nil, &mockTemporalClient{}, nil)
	r.configureMachineStateStarter("task-queue", func(_ context.Context, _ core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		return nil, fmt.Errorf("duplicate: %w", core.ErrWorkflowAlreadyExists)
	})
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")

	err := r.startMachineStateWorkflow(
		context.Background(),
		machineStateSubscription{entrypoint: entrypoint},
		"NICO/v1/machine/host-1/state",
		[]byte(`{
			"machine_id":"host-1",
			"timestamp":"2026-09-18T10:00:00Z",
			"managed_host_state":{
				"state":"failed",
				"machine_id":"component-1",
				"details":{"failed_at":"2026-09-18T09:59:00Z"}
			}
		}`),
	)
	if err != nil {
		t.Fatalf("startMachineStateWorkflow() error = %v, want nil", err)
	}
}

func TestRegistryMachineStateDispatchAttemptMetrics(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	counter, err := provider.Meter("test-mqtt").Int64Counter("maestro_mqtt_machine_state_dispatch_attempts_total")
	if err != nil {
		t.Fatalf("define machine-state dispatch attempt counter: %v", err)
	}
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)
	r.machineStateDispatchAttempts = counter

	var dispatchErr error
	r.configureMachineStateStarter("task-queue", func(_ context.Context, _ core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		return nil, dispatchErr
	})
	sub := machineStateSubscription{entrypoint: scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")}
	const topic = "NICO/v1/machine/host-1/state"
	const failed = `{"machine_id":"host-1","timestamp":"2026-09-18T10:00:00Z","managed_host_state":{"state":"failed","machine_id":"dpu-1","details":{"failed_at":"2026-09-18T09:59:00Z"}}}`
	const nonFailure = `{"machine_id":"host-1","timestamp":"2026-09-18T10:00:00Z","managed_host_state":{"state":"ready","machine_id":"dpu-1"}}`
	const missingIncident = `{"machine_id":"host-1","timestamp":"2026-09-18T10:00:00Z","managed_host_state":{"state":"failed","machine_id":"dpu-1"}}`

	if err := r.startMachineStateWorkflow(t.Context(), sub, topic, []byte(failed)); err != nil {
		t.Fatalf("start valid incident: %v", err)
	}
	dispatchErr = fmt.Errorf("already exists: %w", core.ErrWorkflowAlreadyExists)
	if err := r.startMachineStateWorkflow(t.Context(), sub, topic, []byte(failed)); err != nil {
		t.Fatalf("deduplicate incident: %v", err)
	}
	dispatchErr = fmt.Errorf("temporal unavailable")
	if err := r.startMachineStateWorkflow(t.Context(), sub, topic, []byte(failed)); err == nil {
		t.Fatal("dispatch failure returned nil")
	}
	if err := r.startMachineStateWorkflow(t.Context(), sub, topic, []byte(nonFailure)); err != nil {
		t.Fatalf("ignore non-failure event: %v", err)
	}
	if err := r.startMachineStateWorkflow(t.Context(), sub, topic, []byte(missingIncident)); err != nil {
		t.Fatalf("ignore event without incident key: %v", err)
	}
	if err := r.startMachineStateWorkflow(t.Context(), sub, topic, []byte("{")); err == nil {
		t.Fatal("invalid payload returned nil")
	}
	if err := r.startMachineStateWorkflow(t.Context(), sub, "NICO/v1/machine/host-2/state", []byte(failed)); err == nil {
		t.Fatal("topic mismatch returned nil")
	}
	dispatchErr = nil
	secondEntrypoint := scriptrt.NewTestEntrypoint("another_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{sub.entrypoint, secondEntrypoint}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints() error = %v", err)
	}
	mqttClient.simulateMessage(topic, failed)

	var collected metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &collected); err != nil {
		t.Fatalf("collect machine-state metrics: %v", err)
	}
	got := make(map[string]int64)
	for _, scope := range collected.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "maestro_mqtt_machine_state_dispatch_attempts_total" {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("machine-state metric type = %T, want Sum[int64]", metric.Data)
			}
			for _, point := range sum.DataPoints {
				if len(point.Attributes.ToSlice()) != 1 {
					t.Fatalf("metric attributes = %v, want only outcome", point.Attributes)
				}
				outcome, ok := point.Attributes.Value("outcome")
				if !ok {
					t.Fatalf("missing outcome attribute: %v", point.Attributes)
				}
				got[outcome.AsString()] += point.Value
			}
		}
	}
	for outcome, want := range map[string]int64{
		"started":              3,
		"duplicate":            1,
		"dispatch_error":       1,
		"non_failure":          1,
		"missing_incident_key": 1,
		"invalid_payload":      1,
		"topic_mismatch":       1,
	} {
		if got[outcome] != want {
			t.Errorf("outcome %q count = %d, want %d", outcome, got[outcome], want)
		}
	}
}

func TestRegistryMachineStateRefreshSubscriptionLifecycle(t *testing.T) {
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)
	entrypoint := scriptrt.NewTestEntrypoint("breakfix_machine_state", EntrypointTypeOnMachineState, uuid.New(), "repair.star")

	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints() error = %v", err)
	}
	if !slices.Contains(mqttClient.subscribedTopics(), NICOMachineStateTopic) {
		t.Fatalf("subscribed topics = %v, want %q", mqttClient.subscribedTopics(), NICOMachineStateTopic)
	}

	if err := r.refreshMachineStateEntrypoints(t.Context(), nil); err != nil {
		t.Fatalf("refreshMachineStateEntrypoints(nil) error = %v", err)
	}
	if !slices.Contains(mqttClient.unsubscribedTopics(), NICOMachineStateTopic) {
		t.Fatalf("unsubscribed topics = %v, want %q", mqttClient.unsubscribedTopics(), NICOMachineStateTopic)
	}
}

func TestMachineStateSustainedTrafficKeepsBoundedIncidentDispatch(t *testing.T) {
	mqttClient := newMockMQTTClient()
	registry := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)
	started := make(map[string]bool)
	registry.configureMachineStateStarter("task-queue", func(_ context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		if !req.BoundHistory {
			t.Fatal("incident missing its history guard")
		}
		if started[req.WorkflowID] {
			return nil, core.ErrWorkflowAlreadyExists
		}
		started[req.WorkflowID] = true
		return nil, nil
	})
	entrypoint := scriptrt.NewTestEntrypoint("repair", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	if err := registry.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatal(err)
	}
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for incident := 0; incident < 1000; incident++ {
		payload := fmt.Sprintf(`{"machine_id":"host-1","timestamp":%q,"managed_host_state":{"state":"failed","machine_id":"dpu-1","details":{"failed_at":%q,"source":"state-machine"}}}`, first.Add(time.Duration(incident)*time.Second).Format(time.RFC3339Nano), first.Add(time.Duration(incident)*time.Second).Format(time.RFC3339Nano))
		for delivery := 0; delivery < 2; delivery++ {
			if msg := mqttClient.simulateMessage("NICO/v1/machine/host-1/state", payload); !msg.isAcknowledged() {
				t.Fatal("incident delivery was not acknowledged")
			}
		}
	}
	if len(started) != 1000 {
		t.Fatalf("incident executions=%d; want 1000 deduplicated, individually guarded workflows", len(started))
	}
}

func TestEnsureRegistryPrunesMissingWorkflowAndDelivers(t *testing.T) {
	topic := "sensors/+/state"
	orphanID, runningID := uuid.New(), uuid.New()
	sc := &mockSignalstoreClient{signals: []signalstore.Signal{
		{ID: orphanID, Kind: signalKind, WorkflowID: "missing", RunID: "expired-run", Metadata: map[string]any{"topic": topic}},
		{ID: runningID, Kind: signalKind, WorkflowID: "running", RunID: "active-run", Metadata: map[string]any{"topic": topic}},
	}}
	var delivered []string
	tc := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(_ context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			if workflowID == "missing" && runID == "expired-run" {
				return nil, serviceerror.NewNotFound("workflow history expired")
			}
			if workflowID != "running" || runID != "active-run" {
				t.Fatalf("unexpected describe: %q %q", workflowID, runID)
			}
			return &workflowservice.DescribeWorkflowExecutionResponse{
				WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{Status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING},
			}, nil
		},
		SignalWorkflowFunc: func(_ context.Context, workflowID, runID, signalName string, arg interface{}) error {
			if runID != "active-run" || arg != "ready" {
				t.Errorf("unexpected signal: run=%q payload=%v", runID, arg)
			}
			delivered = append(delivered, workflowID+"/"+signalName)
			return nil
		},
	}
	mqttClient := newMockMQTTClient()
	connectCalls := 0
	m := &Module{
		runtime: &Runtime{
			cfg:    &ModuleConfig{BrokerURL: "tcp://test:1883"},
			sc:     sc,
			logger: slogt.New(t),
			connectFunc: func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, handler pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
				connectCalls++
				mqttClient.defaultHandler = handler
				return mqttClient, nil
			},
		},
	}
	ctx := temporalutil.WithClient(context.Background(), tc)
	if err := m.runtime.ensureConnected(ctx); err != nil {
		t.Fatalf("ensureConnected failed: %v", err)
	}
	if len(sc.removed) != 1 || sc.removed[0] != orphanID.String() {
		t.Fatalf("removed signals = %v, want only %s", sc.removed, orphanID)
	}
	if _, err := m.registerActivity(ctx, registerArgs{Topic: topic, WorkflowID: "new", RunID: "active-run", SignalName: "new-signal"}); err != nil {
		t.Fatalf("registerActivity failed: %v", err)
	}
	if err := m.runtime.ensureConnected(ctx); err != nil {
		t.Fatalf("subsequent ensureConnected failed: %v", err)
	}
	if connectCalls != 1 {
		t.Errorf("connect calls = %d, want 1", connectCalls)
	}
	if msg := mqttClient.simulateMessage("sensors/device1/state", "ready"); !msg.isAcknowledged() {
		t.Error("message was not acknowledged")
	}
	slices.Sort(delivered)
	want := []string{"new/new-signal", "running/" + runningID.String()}
	if !slices.Equal(delivered, want) {
		t.Errorf("deliveries = %v, want %v", delivered, want)
	}
}

func TestRegistrySUBACKResults(t *testing.T) {
	for _, tt := range []struct {
		name    string
		result  map[string]byte
		wantErr bool
	}{
		{name: "qos0", result: map[string]byte{"#": 0}},
		{name: "qos1", result: map[string]byte{"#": 1}},
		{name: "qos2", result: map[string]byte{"#": 2}},
		{name: "rejected", result: map[string]byte{"#": 0x80}, wantErr: true},
		{name: "invalid", result: map[string]byte{"#": 3}, wantErr: true},
		{name: "missing", result: map[string]byte{"other": 1}, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mqttClient := newMockMQTTClient()
			mqttClient.subscribeResults = map[string]map[string]byte{"#": tt.result}
			r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)
			var logs bytes.Buffer
			r.logger = slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
				return slog.NewJSONHandler(io.MultiWriter(w, &logs), nil)
			}))
			err := r.register("#", "wildcard", "run", "signal")
			if (err != nil) != tt.wantErr {
				t.Fatalf("register() error = %v, wantErr %t", err, tt.wantErr)
			}
			if tt.wantErr && !strings.Contains(err.Error(), `"#"`) {
				t.Errorf("error does not name topic: %v", err)
			}
			if got := r.subscriberCount("#"); (got == 0) != tt.wantErr {
				t.Errorf("subscriberCount = %d, want empty = %t", got, tt.wantErr)
			}
			if tt.wantErr && (!strings.Contains(logs.String(), `"msg":"MQTT subscribe failed"`) || !strings.Contains(logs.String(), `"topic":"#"`) || strings.Contains(logs.String(), "subscribed to MQTT topic")) {
				t.Errorf("expected only a subscribe failure naming topic, got %s", logs.String())
			}
			if r.activeTopics["#"] == tt.wantErr {
				t.Errorf("activeTopics = %v, want active = %t", r.activeTopics, !tt.wantErr)
			}
		})
	}
	if err := subscriptionResult("#", &mockToken{}); err == nil {
		t.Fatal("token without SUBACK results was accepted")
	}
}

func TestRegistryRejectedWildcardDoesNotReceiveAllowedMessages(t *testing.T) {
	for _, lifecycle := range []string{"register", "restore", "reconnect"} {
		t.Run(lifecycle, func(t *testing.T) {
			mqttClient := newMockMQTTClient()
			var delivered []string
			tc := &mockTemporalClient{SignalWorkflowFunc: func(_ context.Context, workflowID, _, _ string, _ interface{}) error {
				delivered = append(delivered, workflowID)
				return nil
			}}
			r := newTestRegistry(t, mqttClient, tc, nil)
			const allowed = "sensors/device/state"
			if err := r.register(allowed, "allowed", "run", "allowed-signal"); err != nil {
				t.Fatal(err)
			}
			if lifecycle == "restore" {
				r.setClient(nil)
			}
			if lifecycle != "register" {
				if err := r.register("#", "wildcard", "run", "wildcard-signal"); err != nil {
					t.Fatal(err)
				}
			}
			mqttClient.subscribeResults = map[string]map[string]byte{"#": {"#": 0x80}}
			if lifecycle == "register" {
				if err := r.register("#", "wildcard", "run", "wildcard-signal"); err == nil {
					t.Fatal("broker rejection returned no error")
				}
			} else {
				var buffered *mockMessage
				if lifecycle == "restore" {
					// A stored wildcard must not receive even before its first SUBACK.
					buffered = &mockMessage{topic: allowed, payload: []byte("before SUBACK"), ackDone: make(chan struct{})}
					r.messageHandler(nil, buffered)
					if len(delivered) != 0 {
						t.Fatalf("unacknowledged subscriptions received messages: %v", delivered)
					}
					r.setClient(mqttClient)
				}
				r.resubscribeAll()
				if buffered != nil {
					awaitSubscription(t, buffered.ackDone)
				}
			}
			// Buffered delivery can finish on the subscription-completion goroutine.
			marker := mqttClient.simulateMessage(allowed, "marker")
			awaitSubscription(t, marker.ackDone)
			wantAllowed := []string{"allowed"}
			if lifecycle == "restore" {
				wantAllowed = append(wantAllowed, "allowed")
			}
			if !slices.Equal(delivered, wantAllowed) {
				t.Fatalf("delivered = %v, want %v", delivered, wantAllowed)
			}
			// Retrying the same signal must not bypass a previously rejected SUBACK.
			if err := r.register("#", "wildcard", "run", "wildcard-signal"); err == nil {
				t.Fatal("retry accepted rejected wildcard")
			}
			mqttClient.subscribeResults = nil
			r.resubscribeAll()
			delivered = nil
			recovered := mqttClient.simulateMessage(allowed, "after permission restored")
			awaitSubscription(t, recovered.ackDone)
			slices.Sort(delivered)
			want := []string{"allowed", "wildcard"}
			if lifecycle == "register" {
				want = []string{"allowed"}
			}
			if !slices.Equal(delivered, want) {
				t.Fatalf("deliveries after recovery = %v, want %v", delivered, want)
			}
		})
	}
}

func TestRegistryMachineStateRejectedSUBACK(t *testing.T) {
	mqttClient := newMockMQTTClient()
	r := newTestRegistry(t, mqttClient, &mockTemporalClient{}, nil)
	var starts int
	r.configureMachineStateStarter("task-queue", func(_ context.Context, _ core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
		starts++
		return nil, nil
	})
	entrypoint := scriptrt.NewTestEntrypoint("repair", EntrypointTypeOnMachineState, uuid.New(), "repair.star")
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatal(err)
	}
	// An overlapping allowed subscription can still deliver messages to the default handler.
	if err := r.register("#", "observer", "run", "signal"); err != nil {
		t.Fatal(err)
	}
	mqttClient.subscribeResults = map[string]map[string]byte{NICOMachineStateTopic: {NICOMachineStateTopic: 0x80}}
	r.resubscribeAll()
	mqttClient.simulateMessage("NICO/v1/machine/host-1/state", `{"machine_id":"host-1","timestamp":"2026-09-18T10:00:00Z","managed_host_state":{"state":"failed","machine_id":"dpu-1","details":{"failed_at":"2026-09-18T09:59:00Z"}}}`)
	if starts != 0 {
		t.Fatalf("started %d workflows for rejected machine-state subscription", starts)
	}
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err == nil {
		t.Fatal("refresh accepted rejected machine-state subscription")
	}
	mqttClient.subscribeResults = nil
	if err := r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{entrypoint}); err != nil {
		t.Fatalf("refresh after permission restored: %v", err)
	}
	if !r.activeTopics[NICOMachineStateTopic] {
		t.Fatal("machine-state subscription did not recover")
	}
}
