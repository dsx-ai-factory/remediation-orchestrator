// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestAcknowledgementsAcrossPendingAndActiveTopics(t *testing.T) {
	c := newMockMQTTClient()
	var delivered []string
	r := newTestRegistry(t, c, &mockTemporalClient{SignalWorkflowFunc: func(_ context.Context, wf, _, _ string, _ any) error { delivered = append(delivered, wf); return nil }}, nil)
	r.setClient(nil)
	for _, topic := range []string{"pending", "active"} {
		if err := r.register(topic, topic, "run", topic); err != nil {
			t.Fatal(err)
		}
	}
	r.setClient(c)
	if err := r.register("active", "active", "run", "active"); err != nil {
		t.Fatal(err)
	}
	first := &mockMessage{topic: "pending", ackDone: make(chan struct{})}
	second := &mockMessage{topic: "active", ackDone: make(chan struct{})}
	r.messageHandler(c, first)
	r.messageHandler(c, second)
	if first.isAcknowledged() || second.isAcknowledged() {
		t.Fatal("PUBACK passed a pending earlier publish")
	}
	if err := r.register("pending", "pending", "run", "pending"); err != nil {
		t.Fatal(err)
	}
	awaitSubscription(t, second.ackDone)
	if !first.isAcknowledged() || len(delivered) != 2 || delivered[0] != "pending" || delivered[1] != "active" {
		t.Fatalf("delivery order=%v", delivered)
	}
}

func TestMissingSUBACKExpiresAndAllowsFreshAttempt(t *testing.T) {
	const topic = "sensors/device/state"
	c := newMockMQTTClient()
	var exact, wildcard atomic.Int32
	r := newTestRegistry(t, c, &mockTemporalClient{SignalWorkflowFunc: func(_ context.Context, wf, _, _ string, _ any) error {
		if wf == "exact" {
			exact.Add(1)
		} else {
			wildcard.Add(1)
		}
		return nil
	}}, nil)
	r.setClient(nil)
	if err := r.register(topic, "exact", "run", "exact"); err != nil {
		t.Fatal(err)
	}
	if err := r.register("#", "wildcard", "run", "wildcard"); err != nil {
		t.Fatal(err)
	}
	r.setClient(c)
	if err := r.register(topic, "exact", "run", "exact"); err != nil {
		t.Fatal(err)
	}
	token := &delayedSubscriptionToken{done: make(chan struct{}), mockSubscribeToken: mockSubscribeToken{result: map[string]byte{"#": 1}}}
	started := make(chan struct{})
	var attempts atomic.Int32
	c.subscribeFunc = func(filter string) pahomqtt.Token {
		if attempts.Add(1) == 1 {
			close(started)
			return token
		}
		return &mockSubscribeToken{result: map[string]byte{filter: 1}}
	}
	r.subscriptionWait = time.Nanosecond
	if err := r.register("#", "wildcard", "run", "wildcard"); err == nil {
		t.Fatal("missing SUBACK returned success")
	}
	awaitSubscription(t, started)
	msg := &mockMessage{topic: topic, ackDone: make(chan struct{})}
	r.messageHandler(c, msg)
	r.mu.RLock()
	attempt := r.attempts["#"]
	r.mu.RUnlock()
	attempt.expiry.Reset(0)
	awaitSubscription(t, attempt.done)
	awaitSubscription(t, msg.ackDone)
	if exact.Load() != 1 || wildcard.Load() != 0 {
		t.Fatalf("exact=%d wildcard=%d", exact.Load(), wildcard.Load())
	}
	close(token.done)
	r.mu.RLock()
	active := r.activeTopics["#"]
	r.mu.RUnlock()
	if active {
		t.Fatal("retired attempt became active")
	}
	r.subscriptionWait = subscribeTimeout
	if err := r.register("#", "wildcard", "run", "wildcard"); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts=%d, want fresh subscription", attempts.Load())
	}
}

func TestPendingBufferLimitsAndOverflowACKBarrier(t *testing.T) {
	for _, mode := range []string{"count", "bytes"} {
		t.Run(mode, func(t *testing.T) {
			c := newMockMQTTClient()
			r := newTestRegistry(t, c, &mockTemporalClient{}, nil)
			r.setClient(nil)
			if err := r.register("pending", "workflow", "run", "signal"); err != nil {
				t.Fatal(err)
			}
			var first *mockMessage
			if mode == "count" {
				for i := 0; i < maxPendingMessages; i++ {
					msg := &mockMessage{topic: "pending"}
					if i == 0 {
						first = msg
					}
					r.messageHandler(nil, msg)
				}
			}
			overflow := &mockMessage{topic: "pending"}
			if mode == "bytes" {
				overflow.payload = make([]byte, maxPendingBytes+1)
			}
			r.messageHandler(nil, overflow)
			later := &mockMessage{topic: "other"}
			r.messageHandler(nil, later)
			r.mu.Lock()
			if len(r.pendingMessages) > maxPendingMessages || r.pendingBytes > maxPendingBytes || r.ackBarrier == 0 {
				t.Error("buffer limits not enforced")
			}
			r.rejectedTopics["pending"] = true
			ready := r.startDrainLocked()
			r.mu.Unlock()
			r.drainMessages(ready)
			if first != nil && !first.isAcknowledged() {
				t.Fatal("earlier publish did not drain")
			}
			if overflow.isAcknowledged() || later.isAcknowledged() {
				t.Fatal("overflow or later publish acknowledged without retention")
			}
			r.beginConnection()
			r.messageHandler(nil, &mockMessage{topic: "other", ackDone: make(chan struct{})})
			r.mu.RLock()
			blocked := r.ackBarrier != 0
			r.mu.RUnlock()
			if blocked {
				t.Fatal("overflow barrier survived new connection")
			}
		})
	}
}

func TestReconnectDiscardsOldBufferedCopy(t *testing.T) {
	c := newMockMQTTClient()
	var delivered atomic.Int32
	r := newTestRegistry(t, c, &mockTemporalClient{SignalWorkflowFunc: func(context.Context, string, string, string, any) error { delivered.Add(1); return nil }}, nil)
	r.setClient(nil)
	if err := r.register("topic", "workflow", "run", "signal"); err != nil {
		t.Fatal(err)
	}
	old := &mockMessage{topic: "topic"}
	r.messageHandler(nil, old)
	r.mu.RLock()
	stale := r.pendingMessages[0]
	r.mu.RUnlock()
	r.beginConnection()
	replay := &mockMessage{topic: "topic", ackDone: make(chan struct{})}
	r.messageHandler(nil, replay)
	r.setClient(c)
	r.subscribePending()
	awaitSubscription(t, replay.ackDone)
	r.deliverMessage(stale, true)
	if delivered.Load() != 1 || old.isAcknowledged() {
		t.Fatalf("deliveries=%d old acknowledged=%t", delivered.Load(), old.isAcknowledged())
	}
}

func refreshEntrypoint(t *testing.T, name, topic string) *scriptrt.Entrypoint {
	t.Helper()
	m := &Module{}
	modules := scriptrt.NewModules(scriptrt.WithBuiltin(workflows.NewModule(nil)), scriptrt.WithModule("mqtt", scriptrt.ModuleFunc("mqtt", func(s *scriptrt.Session, logger *slog.Logger) scriptrt.StarDict { return m.ToStarDict(s, logger) }, m.StarTypes()...)))
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), modules)
	script := `def handle(machine_id):
    """Handle an incident.

    Args:
        machine_id: string, the component ID.
    """
    pass
mqtt.on_machine_state("` + name + `", register_workflow(handle), topic="` + topic + `")
`
	session, err := rt.LoadScript(&scriptrt.Script{Name: name + ".star", Contents: script})
	if err != nil {
		t.Fatal(err)
	}
	entrypoint, err := session.GetEntrypoint(EntrypointTypeOnMachineState, name)
	if err != nil {
		t.Fatal(err)
	}
	return entrypoint
}

func TestStaleRefreshCannotPruneNewerSubscriptions(t *testing.T) {
	c := newMockMQTTClient()
	r := newTestRegistry(t, c, &mockTemporalClient{}, nil)
	oldEntry := refreshEntrypoint(t, "old", "old/topic")
	newEntry := refreshEntrypoint(t, "new", "new/topic")
	oldToken := &delayedSubscriptionToken{done: make(chan struct{}), mockSubscribeToken: mockSubscribeToken{result: map[string]byte{"old/topic": 1}}}
	newToken := &delayedSubscriptionToken{done: make(chan struct{}), mockSubscribeToken: mockSubscribeToken{result: map[string]byte{"new/topic": 1}}}
	oldStarted, newStarted := make(chan struct{}), make(chan struct{})
	c.subscribeFunc = func(topic string) pahomqtt.Token {
		if topic == "old/topic" {
			close(oldStarted)
			return oldToken
		}
		close(newStarted)
		return newToken
	}
	oldDone, newDone := make(chan error, 1), make(chan error, 1)
	go func() { oldDone <- r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{oldEntry}) }()
	awaitSubscription(t, oldStarted)
	go func() { newDone <- r.refreshMachineStateEntrypoints(t.Context(), []*scriptrt.Entrypoint{newEntry}) }()
	awaitSubscription(t, newStarted)
	close(oldToken.done)
	select {
	case err := <-oldDone:
		if err == nil || !strings.Contains(err.Error(), "superseded") {
			t.Fatalf("old refresh=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("old refresh stalled")
	}
	r.mu.RLock()
	_, exists := r.machineStateSubs[machineStateSubscriptionKey(newEntry)]
	r.mu.RUnlock()
	if !exists {
		t.Fatal("older refresh pruned newer entry")
	}
	close(newToken.done)
	select {
	case err := <-newDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("new refresh stalled")
	}
	r.mu.RLock()
	count := len(r.machineStateSubs)
	active := r.activeTopics["new/topic"]
	r.mu.RUnlock()
	if count != 1 || !active {
		t.Fatalf("subscriptions=%d active=%t", count, active)
	}
	if err := r.refreshMachineStateEntrypoints(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	r.mu.RLock()
	count = len(r.machineStateSubs)
	r.mu.RUnlock()
	if count != 0 {
		t.Fatal("current refresh failed to prune removed entry")
	}
}
