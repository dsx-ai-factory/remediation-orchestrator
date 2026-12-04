// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func TestForwardWorkflowTargetsCapturedRunsWithoutRetryingRejectedSignals(t *testing.T) {
	var logs bytes.Buffer
	suite := &testsuite.WorkflowTestSuite{}
	suite.SetLogger(temporallog.NewStructuredLogger(slog.New(slog.NewJSONHandler(&logs, nil))))
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(ForwardWorkflow)
	var calls []string
	first := forwardingRecipient{"first", "run-1", "signal-1"}
	second := forwardingRecipient{"second", "run-2", "signal-2"}
	third := forwardingRecipient{"third", "run-3", "signal-3"}
	env.OnSignalExternalWorkflow("default-test-namespace", first.WorkflowID, first.RunID, first.SignalName, "café").Return(nil).Run(func(mock.Arguments) { calls = append(calls, "first:café") }).Once()
	env.OnSignalExternalWorkflow("default-test-namespace", second.WorkflowID, second.RunID, second.SignalName, "café").Return(errors.New("signal count exceeded")).Run(func(mock.Arguments) { calls = append(calls, "second:rejected") }).Once()
	env.OnSignalExternalWorkflow("default-test-namespace", first.WorkflowID, first.RunID, first.SignalName, "two").Return(nil).Run(func(mock.Arguments) { calls = append(calls, "first:two") }).Once()
	env.OnSignalExternalWorkflow("default-test-namespace", third.WorkflowID, third.RunID, third.SignalName, "two").Return(nil).Run(func(mock.Arguments) {
		calls = append(calls, "third:two")
		env.SetContinueAsNewSuggested(true)
	}).Once()
	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflowNoRejection(forwarderUpdateName, "first-update", t, forwardingMessage{Topic: "events", Payload: "café", Recipients: []forwardingRecipient{first, second}})
		env.UpdateWorkflowNoRejection(forwarderUpdateName, "second-update", t, forwardingMessage{Topic: "events", Payload: "two", Recipients: []forwardingRecipient{first, third}})
	}, 0)
	env.ExecuteWorkflow(ForwardWorkflow, []forwardingMessage(nil))
	var continued *workflow.ContinueAsNewError
	if err := env.GetWorkflowError(); !errors.As(err, &continued) {
		t.Fatalf("workflow error = %v, want continue-as-new", err)
	}
	var pending []forwardingMessage
	if err := converter.GetDefaultDataConverter().FromPayloads(continued.Input, &pending); err != nil || len(pending) != 0 {
		t.Fatalf("rollover carried unfinished messages = %+v, err = %v", pending, err)
	}
	want := []string{"first:café", "second:rejected", "first:two", "third:two"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("native signal commands = %v, want %v", calls, want)
	}
	for _, want := range []struct {
		message, workflowID, payload string
	}{
		{"MQTT signal delivered", "first", "café"},
		{"MQTT subscriber signal rejected", "second", "café"},
	} {
		record := mqttLogRecord(t, &logs, want.message)
		if record["topic"] != "events" || record["payload_bytes"] != float64(len(want.payload)) || record["workflow_id"] != want.workflowID || record["run_id"] == nil || record["signal_name"] == nil {
			t.Fatalf("forwarder log missing delivery context: %v", record)
		}
		if _, present := record["payload"]; present {
			t.Fatalf("forwarder log contains raw payload: %v", record)
		}
	}
	env.AssertExpectations(t)
}

func TestForwardWorkflowMissingRunIsTerminalForOneRecipient(t *testing.T) {
	var logs bytes.Buffer
	suite := &testsuite.WorkflowTestSuite{}
	suite.SetLogger(temporallog.NewStructuredLogger(slog.New(slog.NewJSONHandler(&logs, nil))))
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(ForwardWorkflow)
	env.OnSignalExternalWorkflow("default-test-namespace", "gone", "captured-run", "signal", "opaque").Return(&temporal.UnknownExternalWorkflowExecutionError{}).Once()
	env.OnSignalExternalWorkflow("default-test-namespace", "live", "other-run", "signal", "opaque").Return(nil).Run(func(mock.Arguments) { env.SetContinueAsNewSuggested(true) }).Once()
	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflowNoRejection(forwarderUpdateName, "update", t, forwardingMessage{Topic: "events", Payload: "opaque", Recipients: []forwardingRecipient{{"gone", "captured-run", "signal"}, {"live", "other-run", "signal"}}})
	}, 0)
	env.ExecuteWorkflow(ForwardWorkflow, []forwardingMessage(nil))
	var continued *workflow.ContinueAsNewError
	if err := env.GetWorkflowError(); !errors.As(err, &continued) {
		t.Fatalf("workflow error = %v, want continue-as-new", err)
	}
	record := mqttLogRecord(t, &logs, "MQTT subscriber workflow not found; delivery skipped")
	if record["topic"] != "events" || record["payload_bytes"] != float64(len("opaque")) || record["workflow_id"] != "gone" || record["run_id"] != "captured-run" || record["signal_name"] != "signal" || record["error"] == nil {
		t.Fatalf("missing-run log missing delivery context: %v", record)
	}
	if _, present := record["payload"]; present {
		t.Fatalf("missing-run log contains raw payload: %v", record)
	}
	env.AssertExpectations(t)
}

func TestForwardWorkflowRejectsOversizedCheckpointBeforeAcceptance(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterWorkflow(ForwardWorkflow)
	oversizedRejected, fullRejected := false, false
	accepted := strings.Repeat("p", 380*1024)
	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflow(forwarderUpdateName, "oversized", &testsuite.TestUpdateCallback{
			OnReject:   func(err error) { oversizedRejected = strings.Contains(err.Error(), "checkpoint exceeds") },
			OnAccept:   func() { t.Error("oversized checkpoint accepted") },
			OnComplete: func(any, error) { t.Error("oversized checkpoint completed") },
		}, forwardingMessage{Payload: strings.Repeat("x", maxForwardingCheckpointBytes), Recipients: []forwardingRecipient{{"id", "run", "name"}}})
		env.UpdateWorkflowNoRejection(forwarderUpdateName, "accepted", t, forwardingMessage{Payload: accepted, Recipients: []forwardingRecipient{{"id", "run", "name"}}})
		env.UpdateWorkflow(forwarderUpdateName, "temporarily-full", &testsuite.TestUpdateCallback{
			OnReject:   func(err error) { fullRejected = strings.Contains(err.Error(), "checkpoint exceeds") },
			OnAccept:   func() { t.Error("temporarily full checkpoint accepted") },
			OnComplete: func(any, error) { t.Error("temporarily full checkpoint completed") },
		}, forwardingMessage{Payload: strings.Repeat("q", 180*1024), Recipients: []forwardingRecipient{{"id", "run", "name"}}})
	}, 0)
	env.OnSignalExternalWorkflow("default-test-namespace", "id", "run", "name", accepted).Return(nil).Run(func(mock.Arguments) { env.SetContinueAsNewSuggested(true) }).Once()
	env.ExecuteWorkflow(ForwardWorkflow, []forwardingMessage(nil))
	if !oversizedRejected || !fullRejected {
		t.Fatalf("validator rejections: individually oversized=%t temporarily full=%t", oversizedRejected, fullRejected)
	}
	var continued *workflow.ContinueAsNewError
	if err := env.GetWorkflowError(); !errors.As(err, &continued) {
		t.Fatalf("workflow error = %v, want continue-as-new", err)
	}
	env.AssertExpectations(t)
}

func TestForwardWorkflowUpdateDuringOutstandingSignalPreservesRecipientProgress(t *testing.T) {
	a := forwardingRecipient{"a", "run-a", "signal"}
	b := forwardingRecipient{"b", "run-b", "signal"}
	c := forwardingRecipient{"c", "run-c", "signal"}
	var calls []string
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterWorkflow(ForwardWorkflow)
	env.OnSignalExternalWorkflow("default-test-namespace", a.WorkflowID, a.RunID, a.SignalName, "first").After(200 * time.Millisecond).Return(nil).Run(func(mock.Arguments) {
		calls = append(calls, "a")
		env.SetContinueAsNewSuggested(true)
	}).Once()
	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflowNoRejection(forwarderUpdateName, "first", t, forwardingMessage{Payload: "first", Recipients: []forwardingRecipient{a, b}})
	}, 0)
	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflowNoRejection(forwarderUpdateName, "second", t, forwardingMessage{Payload: "second", Recipients: []forwardingRecipient{c}})
	}, 10*time.Millisecond)
	env.ExecuteWorkflow(ForwardWorkflow, []forwardingMessage(nil))
	var continued *workflow.ContinueAsNewError
	if err := env.GetWorkflowError(); !errors.As(err, &continued) {
		t.Fatalf("first run error = %v, want continue-as-new", err)
	}
	var pending []forwardingMessage
	if err := converter.GetDefaultDataConverter().FromPayloads(continued.Input, &pending); err != nil {
		t.Fatal(err)
	}
	want := []forwardingMessage{{Payload: "first", Recipients: []forwardingRecipient{b}}, {Payload: "second", Recipients: []forwardingRecipient{c}}}
	if !reflect.DeepEqual(pending, want) {
		t.Fatalf("checkpoint after a and concurrent update = %+v, want %+v", pending, want)
	}
	env.AssertExpectations(t)

	successor := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	successor.RegisterWorkflow(ForwardWorkflow)
	successor.OnSignalExternalWorkflow("default-test-namespace", b.WorkflowID, b.RunID, b.SignalName, "first").Return(nil).Run(func(mock.Arguments) { calls = append(calls, "b") }).Once()
	successor.OnSignalExternalWorkflow("default-test-namespace", c.WorkflowID, c.RunID, c.SignalName, "second").Return(nil).Run(func(mock.Arguments) {
		calls = append(calls, "c")
		successor.SetContinueAsNewSuggested(true)
	}).Once()
	successor.ExecuteWorkflow(ForwardWorkflow, pending)
	if err := successor.GetWorkflowError(); !errors.As(err, &continued) {
		t.Fatalf("successor error = %v, want continue-as-new", err)
	}
	if !reflect.DeepEqual(calls, []string{"a", "b", "c"}) {
		t.Fatalf("signal order = %v, want a once followed by b, c", calls)
	}
	successor.AssertExpectations(t)
}

func TestForwarderUpdateNeedsWorkerBeforeBrokerAck(t *testing.T) {
	tc := temporaltest.GetSharedTemporal(t).GetClient()
	const queue = "mqtt-forwarder-test"
	firstSignal, secondSignal := uuid.New(), uuid.New()
	recipient := func(ctx workflow.Context, signalName string) (string, error) {
		var payload string
		workflow.GetSignalChannel(ctx, signalName).Receive(ctx, &payload)
		return payload, nil
	}
	first := worker.NewTemporalWorker(tc, queue)
	first.RegisterWorkflow("test/recipient", recipient)
	RegisterForwarder(first)
	stop, err := first.Start()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	run, err := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "recipient", TaskQueue: queue}, "test/recipient", firstSignal.String())
	if err != nil {
		stop()
		t.Fatal(err)
	}
	stop()
	store := &mockSignalstoreClient{signals: []signalstore.Signal{{
		ID: firstSignal, Kind: signalKind, WorkflowID: run.GetID(), RunID: run.GetRunID(),
		Metadata: map[string]any{"topic": "topic"},
	}}}
	registry, err := newTopicRegistry(nil, tc, store, slogt.New(t))
	if err != nil {
		t.Fatal(err)
	}
	registry.taskQueue = queue
	registry.tenantExecutor = workflowexec.NewTenantExecutor(workflowexec.ModeSingle)
	registry.register("topic", run.GetID(), run.GetRunID(), firstSignal.String())
	attemptCtx, stopAttempt := context.WithTimeout(ctx, 500*time.Millisecond)
	brokerHandler, _, drain := newCollectorCallbacks(attemptCtx, registry)
	message := &mockMessage{topic: "topic", payload: []byte("opaque payload")}
	brokerHandler(nil, message)
	drain()
	stopAttempt()
	if message.isAcknowledged() {
		t.Fatal("broker message ACKed without a forwarder worker")
	}
	successor := worker.NewTemporalWorker(tc, queue)
	successor.RegisterWorkflow("test/recipient", recipient)
	RegisterForwarder(successor)
	stopSuccessor, err := successor.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer stopSuccessor()
	second, err := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "second-recipient", TaskQueue: queue}, "test/recipient", secondSignal.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.acceptForwarding(ctx, forwardingMessage{
		Topic: "topic", Payload: "accepted",
		Recipients: []forwardingRecipient{{WorkflowID: second.GetID(), RunID: second.GetRunID(), SignalName: secondSignal.String()}},
	}); err != nil {
		t.Fatalf("update admission with worker: %v", err)
	}
	var got string
	if err := second.Get(ctx, &got); err != nil || got != "accepted" {
		t.Fatalf("admitted update delivery = %q, error %v", got, err)
	}
}

func TestForwarderUpdateAdmissionBoundsFanoutAndRollover(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	logger := slogt.New(t)
	tc := temporaltest.GetSharedTemporal(t).GetClient()
	const queue = "mqtt-capacity-test"
	const recipients = 16
	signalIDs := make([]uuid.UUID, recipients)
	for i := range signalIDs {
		signalIDs[i] = uuid.New()
	}
	raceID := uuid.New()
	receiver := func(ctx workflow.Context) (int, error) {
		for i := range recipients {
			var payload string
			workflow.GetSignalChannel(ctx, signalIDs[i].String()).Receive(ctx, &payload)
			if len(payload) != 380*1024 {
				return 0, fmt.Errorf("signal %d payload length = %d", i, len(payload))
			}
		}
		return recipients, nil
	}
	raceReceiver := func(ctx workflow.Context) (string, error) {
		var payload string
		workflow.GetSignalChannel(ctx, raceID.String()).Receive(ctx, &payload)
		return payload, nil
	}
	w := worker.NewTemporalWorker(tc, queue)
	w.RegisterWorkflow("test/receiver", receiver)
	w.RegisterWorkflow("test/race-receiver", raceReceiver)
	RegisterForwarder(w)
	stop, err := w.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	recipient, err := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "receiver", TaskQueue: queue}, "test/receiver")
	if err != nil {
		t.Fatal(err)
	}
	forwarder, err := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "mqtt-forward", TaskQueue: queue}, forwarderWorkflowName, []forwardingMessage(nil))
	if err != nil {
		t.Fatal(err)
	}
	mqttClient := newMockMQTTClient()
	store := &mockSignalstoreClient{}
	registry, err := newTopicRegistry(mqttClient, tc, store, logger)
	if err != nil {
		t.Fatal(err)
	}
	registry.taskQueue = queue
	registry.tenantExecutor = workflowexec.NewTenantExecutor(workflowexec.ModeSingle)
	for _, id := range signalIDs {
		store.signals = append(store.signals, signalstore.Signal{
			ID: id, Kind: signalKind, WorkflowID: recipient.GetID(), RunID: recipient.GetRunID(),
			Metadata: map[string]any{"topic": "topic"},
		})
		registry.register("topic", recipient.GetID(), recipient.GetRunID(), id.String())
	}
	if err = registry.reconcileBrokerSession(ctx, nil, true); err != nil {
		t.Fatal(err)
	}
	handler, reconnect, drain := newCollectorCallbacks(ctx, registry)
	mqttClient.defaultHandler = handler
	defer drain()
	tooLarge := mqttClient.simulateMessage("topic", strings.Repeat("x", maxForwardingCheckpointBytes))
	if !tooLarge.isAcknowledged() {
		t.Fatal("individually unfit envelope was not skipped and acknowledged")
	}
	select {
	case <-reconnect:
		t.Fatal("skipped envelope requested broker redelivery")
	default:
	}
	// Bypass the collector precheck to verify a rejected Update returns an
	// admission error from the real Temporal server.
	err = registry.acceptForwarding(ctx, forwardingMessage{
		Topic: "topic", Payload: strings.Repeat("x", maxForwardingCheckpointBytes),
		Recipients: []forwardingRecipient{{WorkflowID: recipient.GetID(), RunID: recipient.GetRunID(), SignalName: signalIDs[0].String()}},
	})
	if err == nil || !strings.Contains(err.Error(), "checkpoint exceeds") {
		t.Fatalf("oversized Update admission error = %v, want checkpoint rejection", err)
	}
	accepted := mqttClient.simulateMessage("topic", strings.Repeat("p", 380*1024))
	if !accepted.isAcknowledged() {
		t.Fatal("broker did not acknowledge completed update admission")
	}
	// This update can meet the previous run while it is forwarding the large
	// fanout or while its Continue-As-New is closing. ACK means the handler
	// finished; an error leaves the broker message for redelivery.
	raceRun, err := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "race-receiver", TaskQueue: queue}, "test/race-receiver")
	if err != nil {
		t.Fatal(err)
	}
	raceClient := newMockMQTTClient()
	raceStore := &mockSignalstoreClient{signals: []signalstore.Signal{{
		ID: raceID, Kind: signalKind, WorkflowID: raceRun.GetID(), RunID: raceRun.GetRunID(),
		Metadata: map[string]any{"topic": "race"},
	}}}
	raceRegistry, err := newTopicRegistry(raceClient, tc, raceStore, logger)
	if err != nil {
		t.Fatal(err)
	}
	raceRegistry.taskQueue = queue
	raceRegistry.tenantExecutor = workflowexec.NewTenantExecutor(workflowexec.ModeSingle)
	raceRegistry.register("race", raceRun.GetID(), raceRun.GetRunID(), raceID.String())
	if err = raceRegistry.reconcileBrokerSession(ctx, nil, true); err != nil {
		t.Fatal(err)
	}
	raceHandler, _, drainRace := newCollectorCallbacks(ctx, raceRegistry)
	raceClient.defaultHandler = raceHandler
	defer drainRace()
	raceDone := make(chan *mockMessage, 1)
	go func() { raceDone <- raceClient.simulateMessage("race", "during-rollover") }()

	var got int
	if err := recipient.Get(ctx, &got); err != nil || got != recipients {
		t.Fatalf("fanout delivered %d of %d signals: %v", got, recipients, err)
	}
	raceMessage := <-raceDone
	t.Logf("concurrent update broker ACK=%t", raceMessage.isAcknowledged())
	if raceMessage.isAcknowledged() {
		var raceValue string
		if err := raceRun.Get(ctx, &raceValue); err != nil || raceValue != "during-rollover" {
			t.Fatalf("acknowledged racing update delivered %q: %v", raceValue, err)
		}
	}
	var continued *workflow.ContinueAsNewError
	if err := forwarder.GetWithOptions(ctx, nil, client.WorkflowRunGetOptions{DisableFollowingRuns: true}); !errors.As(err, &continued) {
		t.Fatalf("fanout did not roll over before history limit: %v", err)
	}
}
