// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	broker "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/otel"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	sdkworker "go.temporal.io/sdk/worker"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

func startCollectorBroker(t *testing.T, hooks ...broker.Hook) string {
	t.Helper()
	server := broker.New(nil)
	if err := server.AddHook(new(auth.AllowHook), nil); err != nil {
		t.Fatal(err)
	}
	for _, hook := range hooks {
		if err := server.AddHook(hook, nil); err != nil {
			t.Fatal(err)
		}
	}
	listener := listeners.NewTCP(listeners.Config{ID: "collector", Address: "127.0.0.1:0"})
	if err := server.AddListener(listener); err != nil {
		t.Fatal(err)
	}
	if err := server.Serve(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	})
	return "tcp://" + listener.Address()
}

type collectorBrokerHook struct {
	broker.HookBase
	subscribed chan struct{}
	acked      chan struct{}
}

func (*collectorBrokerHook) ID() string { return "collector-test" }
func (*collectorBrokerHook) Provides(b byte) bool {
	return b == broker.OnSubscribed || b == broker.OnQosComplete
}

func (h *collectorBrokerHook) OnSubscribed(cl *broker.Client, _ packets.Packet, _ []byte) {
	if cl.ID == "maestro-mqtt" {
		select {
		case h.subscribed <- struct{}{}:
		default:
		}
	}
}

func (h *collectorBrokerHook) OnQosComplete(cl *broker.Client, _ packets.Packet) {
	if cl.ID == "maestro-mqtt" {
		select {
		case h.acked <- struct{}{}:
		default:
		}
	}
}

func TestCollectorActivityBrokerAdmissionAndRedelivery(t *testing.T) {
	hook := &collectorBrokerHook{subscribed: make(chan struct{}, 4), acked: make(chan struct{}, 4)}
	address := startCollectorBroker(t, hook)

	publisher := paho.NewClient(paho.NewClientOptions().AddBroker(address).SetClientID("publisher").SetAutoReconnect(false))
	if token := publisher.Connect(); !token.WaitTimeout(5*time.Second) || token.Error() != nil {
		t.Fatalf("publisher connect: %v", token.Error())
	}
	defer publisher.Disconnect(0)

	var failLookup, changeConfig, blockAdmission atomic.Bool
	admissionPending := make(chan struct{}, 1)
	admitted := make(chan string, 4)
	sc := &mockSignalstoreClient{signals: []signalstore.Signal{{ID: uuid.New(), WorkflowID: "recipient", RunID: "run", Metadata: map[string]any{"topic": "sensors/temp"}}}, getErrFor: func() error {
		if failLookup.Load() {
			return errors.New("store unavailable")
		}
		return nil
	}}
	tc := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(context.Context, string, string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{Status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING}}, nil
		},
		AdmitFunc: func(ctx context.Context, _ string, message forwardingMessage, _ client.StartWorkflowOptions) error {
			if blockAdmission.Load() {
				admissionPending <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			}
			admitted <- message.Payload
			return nil
		},
	}
	counter, err := otel.GetMeterProvider().Meter("mqtt-broker-test").Int64Counter("mqtt_broker_test_completions")
	if err != nil {
		t.Fatal(err)
	}
	m := &Module{runtime: newRuntime(&ModuleConfig{BrokerURL: address}, sc, slogt.New(t)), consumerHealthChecks: counter}
	m.runtime.tenantExecutor = workflowexec.NewTenantExecutor(workflowexec.ModeSingle)
	type outcome struct {
		state collectorState
		err   error
	}
	start := func(previous collectorState) (<-chan outcome, context.CancelFunc) {
		ctx, cancel := context.WithCancel(temporalutil.WithClient(context.Background(), tc))
		ctx = tenant.WithConfigRefChangeProbe(ctx, func(context.Context) (bool, error) { return changeConfig.Load(), nil })
		var suite testsuite.WorkflowTestSuite
		env := suite.NewTestActivityEnvironment()
		env.SetTestTimeout(subscriptionRefreshInterval + 5*time.Second)
		env.SetWorkerOptions(sdkworker.Options{BackgroundActivityContext: ctx})
		env.RegisterActivity(m.collectActivity)
		done := make(chan outcome, 1)
		go func() {
			result, err := env.ExecuteActivity(m.collectActivity, previous)
			var state collectorState
			if err == nil {
				err = result.Get(&state)
			}
			done <- outcome{state: state, err: err}
		}()
		return done, cancel
	}
	await := func(ch <-chan struct{}, label string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %s", label)
		}
	}
	drainSubscriptions := func() {
		for {
			select {
			case <-hook.subscribed:
			default:
				return
			}
		}
	}
	awaitSubscription := func(done <-chan outcome, label string) {
		t.Helper()
		select {
		case <-hook.subscribed:
		case result := <-done:
			t.Fatalf("collector ended before %s: %v", label, result.err)
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %s", label)
		}
	}
	awaitAdmission := func(done <-chan outcome, want string) {
		t.Helper()
		select {
		case got := <-admitted:
			if got != want {
				t.Fatalf("admitted payload = %q, want %q", got, want)
			}
		case result := <-done:
			t.Fatalf("collector ended before admission of %q: %v", want, result.err)
		case <-time.After(10 * time.Second):
			t.Fatalf("broker message %q was not admitted", want)
		}
	}
	publish := func(body string) {
		t.Helper()
		token := publisher.Publish("sensors/temp", 1, false, body)
		if !token.WaitTimeout(5*time.Second) || token.Error() != nil {
			t.Fatalf("publish: %v", token.Error())
		}
	}
	waitOutcome := func(done <-chan outcome) outcome {
		t.Helper()
		select {
		case result := <-done:
			return result
		case <-time.After(subscriptionRefreshInterval + 5*time.Second):
			t.Fatal("collector did not return")
			return outcome{}
		}
	}

	drainSubscriptions()
	first, stopFirst := start(collectorState{})
	defer stopFirst()
	awaitSubscription(first, "first subscription")
	publish("delivered")
	awaitAdmission(first, "delivered")
	await(hook.acked, "broker PUBACK after admission")
	changeConfig.Store(true)
	firstResult := waitOutcome(first)
	if firstResult.err != nil || len(firstResult.state.Topics) != 1 || firstResult.state.Topics[0] != "sensors/temp" {
		t.Fatalf("config-change checkpoint = %+v, error = %v", firstResult.state, firstResult.err)
	}
	changeConfig.Store(false)

	drainSubscriptions()
	second, stopSecond := start(firstResult.state)
	defer stopSecond()
	awaitSubscription(second, "resumed subscription")
	publish("second-session primer")
	awaitAdmission(second, "second-session primer")
	await(hook.acked, "broker PUBACK after second-session admission")
	failLookup.Store(true)
	publish("retry")
	if result := waitOutcome(second); result.err == nil {
		t.Fatal("failed lookup did not end the activity")
	}
	select {
	case <-hook.acked:
		t.Fatal("failed lookup ACKed the delivery")
	default:
	}
	failLookup.Store(false)

	drainSubscriptions()
	third, stopThird := start(firstResult.state)
	defer stopThird()
	awaitSubscription(third, "third subscription")
	awaitAdmission(third, "retry")
	await(hook.acked, "broker PUBACK after redelivery admission")
	stopThird()
	_ = waitOutcome(third)

	drainSubscriptions()
	fourth, stopFourth := start(firstResult.state)
	defer stopFourth()
	awaitSubscription(fourth, "handoff subscription")
	publish("fourth-session primer")
	awaitAdmission(fourth, "fourth-session primer")
	await(hook.acked, "broker PUBACK after fourth-session admission")
	blockAdmission.Store(true)
	publish("interrupted")
	await(admissionPending, "pending forwarding admission")
	stopFourth()
	_ = waitOutcome(fourth)
	select {
	case <-hook.acked:
		t.Fatal("interrupted admission ACKed the delivery")
	default:
	}
	blockAdmission.Store(false)
	drainSubscriptions()
	fifth, stopFifth := start(firstResult.state)
	defer stopFifth()
	awaitSubscription(fifth, "fifth subscription")
	awaitAdmission(fifth, "interrupted")
	await(hook.acked, "broker PUBACK after interrupted admission redelivery")
	stopFifth()
	_ = waitOutcome(fifth)
}

type missingGrantHook struct{ broker.HookBase }

func (*missingGrantHook) ID() string              { return "missing-grant-test" }
func (*missingGrantHook) Provides(code byte) bool { return code == broker.OnSubscribe }
func (*missingGrantHook) OnSubscribe(_ *broker.Client, pk packets.Packet) packets.Packet {
	if len(pk.Filters) == 1 && pk.Filters[0].Filter == "z/failing" {
		// The client sees a SUBACK with no matching grant after sending the
		// filter. This models an uncertain broker outcome, not a denial.
		pk.Filters = nil
	}
	return pk
}

func TestCollectorReconciliationHeartbeatsHints(t *testing.T) {
	address := startCollectorBroker(t, new(missingGrantHook))
	primer := paho.NewClient(paho.NewClientOptions().AddBroker(address).SetClientID("maestro-mqtt").SetCleanSession(false).SetAutoReconnect(false))
	if token := primer.Connect(); !token.WaitTimeout(5*time.Second) || token.Error() != nil {
		t.Fatalf("prime persistent broker session: %v", token.Error())
	}
	primer.Disconnect(0)

	sc := &mockSignalstoreClient{}
	for _, topic := range []string{"a/old", "b/healthy", "z/failing"} {
		sc.signals = append(sc.signals, signalstore.Signal{ID: uuid.New(), WorkflowID: "workflow", RunID: "run", Metadata: map[string]any{"topic": topic}})
	}
	tc := &mockTemporalClient{DescribeWorkflowExecutionFunc: func(context.Context, string, string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
		return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{Status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING}}, nil
	}}
	counter, err := otel.GetMeterProvider().Meter("mqtt-checkpoint-test").Int64Counter("mqtt_checkpoint_test_completions")
	if err != nil {
		t.Fatal(err)
	}
	want := collectorState{Topics: []string{"a/old", "b/healthy", "z/failing"}}
	run := func(label string, store *mockSignalstoreClient, previous collectorState) {
		t.Helper()
		module := &Module{runtime: newRuntime(&ModuleConfig{BrokerURL: address}, store, slogt.New(t)), consumerHealthChecks: counter}
		attempt := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
		attempt.SetTestTimeout(subscriptionRefreshInterval + subscribeTimeout + 5*time.Second)
		attempt.SetWorkerOptions(sdkworker.Options{BackgroundActivityContext: temporalutil.WithClient(context.Background(), tc)})
		attempt.RegisterActivity(module.collectActivity)
		attempt.SetHeartbeatDetails(previous)
		var states []collectorState
		attempt.SetOnActivityHeartbeatListener(func(_ *activity.Info, details converter.EncodedValues) {
			var state collectorState
			if err := details.Get(&state); err != nil {
				t.Error(err)
			}
			states = append(states, state)
		})
		if _, err := attempt.ExecuteActivity(module.collectActivity, collectorState{}); err == nil || len(states) == 0 {
			t.Fatalf("failed reconciliation: error=%v checkpoints=%v", err, states)
		}
		got := states[len(states)-1]
		if !slices.Equal(got.Topics, want.Topics) {
			t.Fatalf("%s partial checkpoint = %+v, want %+v", label, got, want)
		}
	}

	run("initial", sc, collectorState{Topics: []string{"a/old"}})
	run("obsolete hint", sc, collectorState{Topics: []string{"old/only"}})

	var reads atomic.Int32
	periodicStore := &mockSignalstoreClient{}
	first := signalstore.Signal{ID: uuid.New(), WorkflowID: "workflow", RunID: "run", Metadata: map[string]any{"topic": "a/old"}}
	newHealthy := signalstore.Signal{ID: uuid.New(), WorkflowID: "workflow", RunID: "run", Metadata: map[string]any{"topic": "b/healthy"}}
	newUncertain := signalstore.Signal{ID: uuid.New(), WorkflowID: "workflow", RunID: "run", Metadata: map[string]any{"topic": "z/failing"}}
	periodicStore.onGet = func(context.Context) {
		periodicStore.signals = []signalstore.Signal{first}
		if reads.Add(1) > 1 {
			periodicStore.signals = append(periodicStore.signals, newHealthy, newUncertain)
		}
	}
	run("periodic", periodicStore, collectorState{Topics: []string{"a/old"}})
	if reads.Load() < 2 {
		t.Fatalf("periodic reconciliation ran after only %d discovery reads", reads.Load())
	}
}

type brokerCredentialsHook struct {
	broker.HookBase
	seen         chan [2]string
	unsubscribed chan string
}

func (*brokerCredentialsHook) ID() string { return "collector-credentials-test" }
func (*brokerCredentialsHook) Provides(code byte) bool {
	return code == broker.OnConnect || code == broker.OnUnsubscribed
}

func (h *brokerCredentialsHook) OnConnect(cl *broker.Client, pk packets.Packet) error {
	if cl.ID == "maestro-mqtt" {
		h.seen <- [2]string{string(pk.Connect.Username), string(pk.Connect.Password)}
	}
	return nil
}

func (h *brokerCredentialsHook) OnUnsubscribed(cl *broker.Client, pk packets.Packet) {
	if cl.ID == "maestro-mqtt" && len(pk.Filters) == 1 {
		h.unsubscribed <- pk.Filters[0].Filter
	}
}

func TestCollectorCredentialFreeStateAndBrokerAuthentication(t *testing.T) {
	const user, password = "userSentinel", "passwordSentinel"
	hook := &brokerCredentialsHook{seen: make(chan [2]string, 1), unsubscribed: make(chan string, 1)}
	address := startCollectorBroker(t, hook)
	primer := paho.NewClient(paho.NewClientOptions().AddBroker(address).SetClientID("maestro-mqtt").SetCleanSession(false).SetAutoReconnect(false))
	if token := primer.Connect(); !token.WaitTimeout(5*time.Second) || token.Error() != nil {
		t.Fatalf("prime persistent broker session: %v", token.Error())
	}
	if token := primer.Subscribe("a/old", 1, nil); !token.WaitTimeout(5*time.Second) || token.Error() != nil {
		t.Fatalf("prime old subscription: %v", token.Error())
	}
	primer.Disconnect(0)
	<-hook.seen
	brokerURL := strings.Replace(address, "tcp://", "tcp://"+user+":"+password+"@", 1) + "?token=querySentinel#fragmentSentinel"
	counter, err := otel.GetMeterProvider().Meter("mqtt-credential-test").Int64Counter("mqtt_credential_test_completions")
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(io.MultiWriter(w, &logs), nil)
	}))
	module := &Module{runtime: newRuntime(&ModuleConfig{BrokerURL: brokerURL}, &mockSignalstoreClient{}, logger), consumerHealthChecks: counter}
	ctx := tenant.WithConfigRefChangeProbe(temporalutil.WithClient(context.Background(), &mockTemporalClient{}), func(context.Context) (bool, error) { return true, nil })
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.SetTestTimeout(subscriptionRefreshInterval + 5*time.Second)
	env.SetWorkerOptions(sdkworker.Options{BackgroundActivityContext: ctx})
	env.RegisterActivity(module.collectActivity)
	// An earlier activity may have recorded URL credentials in its heartbeat.
	env.SetHeartbeatDetails(struct {
		BrokerURL string
		ClientID  string
		Topics    []string
	}{"tcp://oldUser:oldPassword@" + strings.TrimPrefix(address, "tcp://"), "maestro-mqtt", []string{"a/old"}})
	var states []map[string][]string
	env.SetOnActivityHeartbeatListener(func(_ *activity.Info, details converter.EncodedValues) {
		var state map[string][]string
		if decodeErr := details.Get(&state); decodeErr != nil {
			t.Error(decodeErr)
		}
		states = append(states, state)
	})
	result, err := env.ExecuteActivity(module.collectActivity, collectorState{})
	if err != nil {
		t.Fatal(err)
	}
	var state map[string][]string
	if decodeErr := result.Get(&state); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	select {
	case got := <-hook.seen:
		if got != [2]string{user, password} {
			t.Fatalf("broker received credentials %q, want configured user and password", got)
		}
	default:
		t.Fatal("broker did not receive CONNECT credentials")
	}
	if len(states) == 0 {
		t.Fatal("no final heartbeat")
	}
	select {
	case got := <-hook.unsubscribed:
		if got != "a/old" {
			t.Fatalf("resumed-session cleanup filter = %q, want a/old", got)
		}
	default:
		t.Fatal("resumed session discarded the previous cleanup hint")
	}
	for i, item := range append(states, state) {
		topics, ok := item["Topics"]
		if len(item) != 1 || !ok {
			t.Fatalf("collector persisted fields beyond topic hints: %v", item)
		}
		if i >= len(states)-1 && len(topics) != 0 {
			t.Fatalf("final heartbeat or result retained a confirmed-removed hint: %v", item)
		}
	}
	for _, secret := range []string{user, password, "querySentinel", "fragmentSentinel"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("connection log exposed URL secret %q", secret)
		}
	}
	if !strings.Contains(logs.String(), `"broker_url":"`+address+`"`) {
		t.Fatalf("connection log lost safe broker context: %s", logs.String())
	}
}

func TestCollectorLocalBrokerSkipsOversizedFilterAndDeliversHealthyTraffic(t *testing.T) {
	address := startCollectorBroker(t)
	invalid := "a/" + strings.Repeat("x", 65532) + "é"
	healthyID := uuid.New()
	sc := &mockSignalstoreClient{signals: []signalstore.Signal{
		{ID: uuid.New(), Kind: signalKind, WorkflowID: "invalid", RunID: "run", Metadata: map[string]any{"topic": invalid}},
		{ID: healthyID, Kind: signalKind, WorkflowID: "healthy", RunID: "run", Metadata: map[string]any{"topic": "a/#"}},
	}}
	admitted := make(chan forwardingMessage, 1)
	tc := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(context.Context, string, string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflow.WorkflowExecutionInfo{Status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING}}, nil
		},
		AdmitFunc: func(_ context.Context, _ string, message forwardingMessage, _ client.StartWorkflowOptions) error {
			admitted <- message
			return nil
		},
	}
	r, err := newTopicRegistry(nil, tc, sc, slogt.New(t))
	if err != nil {
		t.Fatal(err)
	}
	r.tenantExecutor = workflowexec.NewTenantExecutor(workflowexec.ModeSingle)
	handler, _, drain := newCollectorCallbacks(t.Context(), r)
	defer drain()
	mqttClient, _, err := connectBroker(&ModuleConfig{BrokerURL: address, MQTTClientID: "maestro-mqtt"}, handler, make(chan error, 1), slogt.New(t))
	if err != nil {
		t.Fatal(err)
	}
	defer mqttClient.Disconnect(0)
	r.setClient(mqttClient)
	if err := r.rebuildFromStore(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileBrokerSession(t.Context(), nil, false); err != nil {
		t.Fatal(err)
	}
	if got := r.brokerTopicsSnapshot(); !slices.Equal(got, []string{"a/#"}) {
		t.Fatalf("broker topics = %v, want healthy filter only", got)
	}
	publisher := paho.NewClient(paho.NewClientOptions().AddBroker(address).SetClientID("publisher").SetAutoReconnect(false))
	if token := publisher.Connect(); !token.WaitTimeout(5*time.Second) || token.Error() != nil {
		t.Fatalf("publisher connect: %v", token.Error())
	}
	defer publisher.Disconnect(0)
	if token := publisher.Publish("a/anything", 1, false, "payload"); !token.WaitTimeout(5*time.Second) || token.Error() != nil {
		t.Fatalf("publisher publish: %v", token.Error())
	}
	select {
	case message := <-admitted:
		if !slices.Equal(message.Recipients, []forwardingRecipient{{"healthy", "run", healthyID.String()}}) {
			t.Fatalf("accepted recipients = %+v, want healthy waiter", message.Recipients)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("healthy broker delivery was not admitted")
	}
}

func TestCollectorConnectsToPathOnlyUnixBroker(t *testing.T) {
	dir, err := os.MkdirTemp("", "mqtt-unix-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if removeErr := os.RemoveAll(dir); removeErr != nil {
			t.Error(removeErr)
		}
	})

	server := broker.New(nil)
	if hookErr := server.AddHook(new(auth.AllowHook), nil); hookErr != nil {
		t.Fatal(hookErr)
	}
	listener := listeners.NewUnixSock(listeners.Config{ID: "collector-unix", Address: filepath.Join(dir, "broker.sock")})
	if listenerErr := server.AddListener(listener); listenerErr != nil {
		t.Fatal(listenerErr)
	}
	if serveErr := server.Serve(); serveErr != nil {
		t.Fatal(serveErr)
	}
	t.Cleanup(func() {
		if closeErr := server.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})

	address := "unix://" + listener.Address()
	mqttClient, _, err := connectBroker(&ModuleConfig{BrokerURL: address, MQTTClientID: "maestro-mqtt"}, nil, make(chan error, 1), slogt.New(t))
	if err != nil {
		t.Fatalf("path-only Unix broker %q: %v", address, err)
	}
	mqttClient.Disconnect(0)
}

func TestCollectorConnectionErrorsHideURLCredentials(t *testing.T) {
	for i, brokerURL := range []string{
		"tcp://userSentinel:passwordSentinel@127.0.0.1:1?token=querySentinel#fragmentSentinel",
		"ws://userSentinel:passwordSentinel@127.0.0.1:1/mqtt?token=querySentinel#fragmentSentinel",
		"tcp://userSentinel:passwordSentinel%@127.0.0.1:1",
	} {
		_, _, err := connectBroker(&ModuleConfig{BrokerURL: brokerURL, MQTTClientID: "maestro-mqtt"}, nil, make(chan error, 1), slogt.New(t))
		if err == nil {
			t.Fatal("invalid or unreachable broker connected")
		}
		for _, secret := range []string{"userSentinel", "passwordSentinel", "querySentinel", "fragmentSentinel"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("connection error exposed URL secret: %v", err)
			}
		}
		if i == 0 {
			var dialErr *net.OpError
			if !errors.As(err, &dialErr) {
				t.Fatalf("connection error lost its transport cause: %v", err)
			}
		}
	}
}

func TestCollectorActivityPreservesCheckpointBeforeSessionReconcile(t *testing.T) {
	counter, err := otel.GetMeterProvider().Meter("mqtt-test").Int64Counter("mqtt-collector-health-checks")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		previous any
		want     []string
	}{
		{name: "topic-only checkpoint", previous: collectorState{Topics: []string{"obsolete/filter"}}, want: []string{"obsolete/filter"}},
		{name: "legacy checkpoint with URL credentials", previous: struct {
			BrokerURL string
			ClientID  string
			Topics    []string
		}{"tcp://oldUser:oldPassword@test:1883", "maestro-mqtt", []string{"obsolete/filter"}}, want: []string{"obsolete/filter"}},
		{name: "fresh activity", previous: collectorState{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			heartbeat := make(chan struct{}, 1)
			sc := &mockSignalstoreClient{
				getErr: errors.New("store unavailable"),
				onGet: func(ctx context.Context) {
					select {
					case <-heartbeat:
					case <-ctx.Done():
					}
				},
			}
			m := &Module{runtime: newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, sc, slogt.New(t)), consumerHealthChecks: counter}
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			env.SetTestTimeout(collectHeartbeatInterval + 5*time.Second)
			env.SetWorkerOptions(sdkworker.Options{BackgroundActivityContext: temporalutil.WithClient(context.Background(), &mockTemporalClient{})})
			env.RegisterActivity(m.collectActivity)
			env.SetHeartbeatDetails(tc.previous)
			var checkpoints []map[string][]string
			env.SetOnActivityHeartbeatListener(func(_ *activity.Info, details converter.EncodedValues) {
				var state map[string][]string
				if err := details.Get(&state); err != nil {
					t.Errorf("decode heartbeat: %v", err)
				}
				checkpoints = append(checkpoints, state)
				select {
				case heartbeat <- struct{}{}:
				default:
				}
			})
			if _, err := env.ExecuteActivity(m.collectActivity, collectorState{}); err == nil {
				t.Fatal("discovery failure should end the activity")
			}
			if len(checkpoints) == 0 {
				t.Fatal("no heartbeat before discovery failed")
			}
			got := checkpoints[len(checkpoints)-1]
			topics, ok := got["Topics"]
			if len(got) != 1 || !ok || !slices.Equal(topics, tc.want) {
				t.Fatalf("pre-connect checkpoint = %+v, want topic filters %v only", got, tc.want)
			}
		})
	}
}
