// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
)

const signalKind = "mqtt/on_topic"

const (
	subscribeTimeout                   = 10 * time.Second
	signalWorkflowTimeout              = 10 * time.Second
	signalStoreTimeout                 = 10 * time.Second
	machineStateDispatchBudget         = 10 * time.Second
	machineStateDispatchAttemptTimeout = 3 * time.Second
)

var machineStateDispatchRetryDelays = [...]time.Duration{200 * time.Millisecond, 500 * time.Millisecond}

type subscription struct {
	workflowID string
	runID      string
	signalName string
}

type topicRegistry struct {
	callbackMu                   sync.Mutex
	callbacks                    sync.WaitGroup
	closing                      bool
	mu                           sync.RWMutex
	subs                         map[string][]subscription
	activeTopics                 map[string]bool
	attempts                     map[string]*subscriptionAttempt
	rejectedTopics               map[string]bool
	generation                   uint64
	pendingMessages              []pahomqtt.Message
	drainingMessages             bool
	subscriptionWait             time.Duration
	connection                   uint64
	nextMessage                  uint64
	ackBarrier                   uint64
	pendingBytes                 int
	refreshGeneration            uint64
	machineStateSubs             map[string]machineStateSubscription
	client                       pahomqtt.Client
	tc                           client.Client
	sc                           signalstore.Client
	logger                       *slog.Logger
	machineStateDispatchAttempts metric.Int64Counter

	taskQueue       string
	executeWorkflow executeWorkflowFunc
}

func newTopicRegistry(mqttClient pahomqtt.Client, tc client.Client, sc signalstore.Client, logger *slog.Logger) (*topicRegistry, error) {
	dispatchAttempts, err := otel.GetMeterProvider().Meter("maestro-mqtt").Int64Counter(
		"maestro_mqtt_machine_state_dispatch_attempts_total",
		metric.WithDescription("NICo machine-state processing attempts per matching subscription, grouped by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("define MQTT machine-state dispatch attempt counter: %w", err)
	}
	if dispatchAttempts == nil {
		return nil, errors.New("define MQTT machine-state dispatch attempt counter: instrument is nil")
	}
	return &topicRegistry{
		subs:             make(map[string][]subscription),
		activeTopics:     make(map[string]bool),
		attempts:         make(map[string]*subscriptionAttempt),
		rejectedTopics:   make(map[string]bool),
		subscriptionWait: subscribeTimeout,
		machineStateSubs: make(map[string]machineStateSubscription),
		client:           mqttClient,
		tc:               tc,
		sc:               sc,
		// Correlate one registry's lifecycle without exposing connection settings
		// or reusing its identity after an application or failed attempt is replaced.
		logger:                       logger.With("registry", uuid.NewString()),
		machineStateDispatchAttempts: dispatchAttempts,
	}, nil
}

func (r *topicRegistry) rebuildFromStore(ctx context.Context) error {
	if r.sc == nil {
		return errors.New("mqtt signalstore client is nil")
	}

	signals, err := r.sc.Get(ctx, signalstore.WithKind(signalKind))
	if err != nil {
		return err
	}

	var registered int
	var rebuildErrs []error
	for _, sig := range signals {
		topic, _ := sig.Metadata["topic"].(string)
		if topic == "" {
			continue
		}

		desc, descErr := r.tc.DescribeWorkflowExecution(ctx, sig.WorkflowID, sig.RunID)
		var notFoundErr *serviceerror.NotFound
		if descErr != nil && !errors.As(descErr, &notFoundErr) {
			r.logger.Warn("failed to describe workflow during MQTT rebuild",
				"signal_id", sig.ID.String(),
				"workflow_id", sig.WorkflowID,
				"topic", topic,
				"error", descErr,
			)
			rebuildErrs = append(rebuildErrs, fmt.Errorf("describe workflow %q run %q for MQTT signal %q: %w", sig.WorkflowID, sig.RunID, sig.ID.String(), descErr))
			continue
		}
		if notFoundErr != nil || desc == nil || desc.WorkflowExecutionInfo == nil || desc.WorkflowExecutionInfo.Status != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
			r.logger.Info("removing stale MQTT signal for missing or non-running workflow",
				"signal_id", sig.ID.String(),
				"workflow_id", sig.WorkflowID,
				"topic", topic,
			)
			if err := r.sc.Remove(ctx, sig.ID.String()); err != nil {
				r.logger.Warn("failed to remove stale MQTT signal",
					"signal_id", sig.ID.String(),
					"workflow_id", sig.WorkflowID,
					"topic", topic,
					"error", err,
				)
				rebuildErrs = append(rebuildErrs, fmt.Errorf("remove stale MQTT signal %q: %w", sig.ID.String(), err))
			}
			continue
		}

		if err := r.register(topic, sig.WorkflowID, sig.RunID, sig.ID.String()); err != nil {
			r.logger.Warn("failed to restore MQTT subscription",
				"signal_id", sig.ID.String(),
				"workflow_id", sig.WorkflowID,
				"topic", topic,
				"error", err,
			)
			rebuildErrs = append(rebuildErrs, fmt.Errorf("restore MQTT subscription for signal %q topic %q: %w", sig.ID.String(), topic, err))
			continue
		}
		registered++
	}

	r.logger.Info("rebuilt MQTT subscriptions from signalstore",
		"total_signals", len(signals),
		"registered", registered,
	)
	return errors.Join(rebuildErrs...)
}

func (r *topicRegistry) register(topic, workflowID, runID, signalName string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	exists := false
	for _, sub := range r.subs[topic] {
		if sub.signalName == signalName {
			exists = true
			break
		}
	}
	if !exists {
		r.subs[topic] = append(r.subs[topic], subscription{workflowID: workflowID, runID: runID, signalName: signalName})
	}
	if r.client != nil && !r.activeTopics[topic] {
		if err := r.subscribeLocked(topic); err != nil {
			if !exists {
				r.subs[topic] = slices.DeleteFunc(r.subs[topic], func(sub subscription) bool { return sub.signalName == signalName })
				if len(r.subs[topic]) == 0 {
					delete(r.subs, topic)
				}
				if r.topicSubscriptionCountLocked(topic) == 0 {
					r.invalidateAttemptLocked(topic)
				}
			}
			return err
		}
	}
	return nil
}

func (r *topicRegistry) deregister(signalName string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for topic, subs := range r.subs {
		originalLen := len(subs)
		r.subs[topic] = slices.DeleteFunc(subs, func(s subscription) bool {
			return s.signalName == signalName
		})
		if len(r.subs[topic]) == originalLen {
			continue
		}
		if len(r.subs[topic]) == 0 {
			delete(r.subs, topic)
			if r.topicSubscriptionCountLocked(topic) == 0 {
				r.unsubscribeLocked(topic)
			}
		}
		return
	}
}

func (r *topicRegistry) deregisterWorkflow(workflowID, runID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for topic, subs := range r.subs {
		filtered := slices.DeleteFunc(subs, func(s subscription) bool {
			return s.workflowID == workflowID && s.runID == runID
		})
		if len(filtered) == len(subs) {
			continue
		}
		if len(filtered) == 0 {
			delete(r.subs, topic)
			if r.topicSubscriptionCountLocked(topic) == 0 {
				r.unsubscribeLocked(topic)
			}
			continue
		}
		r.subs[topic] = filtered
	}
}

func (r *topicRegistry) resubscribeAll() {
	if !r.beginCallback() {
		return
	}
	defer r.callbacks.Done()

	r.mu.Lock()
	// Stored intent must not authorize local delivery until the broker accepts it.
	r.resetSubscriptionsLocked()
	r.mu.Unlock()
	r.subscribePending()
}

func (r *topicRegistry) subscribePending() {
	if !r.beginCallback() {
		return
	}
	defer r.callbacks.Done()

	r.mu.RLock()
	topics := r.topicsLocked()
	r.mu.RUnlock()

	var failed int
	for _, topic := range topics {
		r.mu.Lock()
		if r.client == nil || r.topicSubscriptionCountLocked(topic) == 0 || r.activeTopics[topic] {
			r.mu.Unlock()
			continue
		}
		if err := r.subscribeLocked(topic); err != nil {
			failed++
		}
		r.mu.Unlock()
	}
	r.logger.Info("resubscribed all MQTT topics after reconnect",
		"count", len(topics),
		"failed", failed,
	)
}

func (r *topicRegistry) setClient(c pahomqtt.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.client != c {
		if r.client != nil {
			r.beginConnectionLocked()
		} else {
			r.resetSubscriptionsLocked()
		}
	}
	r.client = c
}

func (r *topicRegistry) subscriberCount(topic string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.subs[topic])
}

func (r *topicRegistry) topicSubscriptionCountLocked(topic string) int {
	count := len(r.subs[topic])
	for _, sub := range r.machineStateSubs {
		if sub.topic == topic {
			count++
		}
	}
	return count
}

func (r *topicRegistry) topicsLocked() []string {
	seen := make(map[string]struct{}, len(r.subs)+len(r.machineStateSubs))
	for topic := range r.subs {
		seen[topic] = struct{}{}
	}
	for _, sub := range r.machineStateSubs {
		seen[sub.topic] = struct{}{}
	}

	topics := make([]string, 0, len(seen))
	for topic := range seen {
		topics = append(topics, topic)
	}
	return topics
}

func (r *topicRegistry) unsubscribeLocked(topic string) {
	r.invalidateAttemptLocked(topic)
	if r.client == nil {
		return
	}
	token := r.client.Unsubscribe(topic)
	if !token.WaitTimeout(subscribeTimeout) {
		r.logger.Warn("MQTT unsubscribe timed out", "topic", topic)
	} else if err := token.Error(); err != nil {
		r.logger.Warn("MQTT unsubscribe failed", "topic", topic, "error", err)
	} else {
		r.logger.Info("unsubscribed from MQTT topic", "topic", topic)
	}
}

func mqttTopicMatch(pattern, topic string) bool {
	patternParts := strings.Split(pattern, "/")
	topicParts := strings.Split(topic, "/")

	for i, p := range patternParts {
		if p == "#" {
			return true
		}
		if i >= len(topicParts) {
			return false
		}
		if p != "+" && p != topicParts[i] {
			return false
		}
	}
	return len(patternParts) == len(topicParts)
}

func (r *topicRegistry) beginCallback() bool {
	r.callbackMu.Lock()
	defer r.callbackMu.Unlock()
	if r.closing {
		return false
	}
	// Admission and the closing flag share a lock so Add cannot race a zero-count Wait.
	r.callbacks.Add(1)
	return true
}

func (r *topicRegistry) close() {
	r.callbackMu.Lock()
	r.closing = true
	r.callbackMu.Unlock()
	// Keep the broker connection alive until admitted handlers have acknowledged
	// their messages. Otherwise a completed signal can be redelivered on restart.
	r.callbacks.Wait()
	r.mu.RLock()
	connection := r.client
	r.mu.RUnlock()
	if connection != nil {
		connection.Disconnect(250)
	}
}

func (r *topicRegistry) messageHandler(_ pahomqtt.Client, msg pahomqtt.Message) {
	if !r.beginCallback() {
		return
	}
	defer r.callbacks.Done()

	r.mu.Lock()
	r.nextMessage++
	message := &connectionMessage{Message: msg, connection: r.connection, sequence: r.nextMessage}
	r.mu.Unlock()
	r.deliverMessage(message, false)
}

func (r *topicRegistry) deliverMessage(msg pahomqtt.Message, fromBuffer bool) {
	topic := msg.Topic()

	r.mu.Lock()
	message := msg.(*connectionMessage)
	if message.connection != r.connection || (r.ackBarrier != 0 && message.sequence >= r.ackBarrier) {
		r.mu.Unlock()
		return
	}
	// A later PUBACK must never pass a publish still waiting for subscription validation.
	if (!fromBuffer && (r.drainingMessages || len(r.pendingMessages) > 0)) || r.messagePendingLocked(msg.Topic()) {
		if len(r.pendingMessages) >= maxPendingMessages || r.pendingBytes+message.size() > maxPendingBytes {
			// The broker retains this QoS 1 message. Stop accepting later messages on this connection too.
			r.ackBarrier = message.sequence
			r.logger.Error("MQTT pending message buffer full; delivery requires reconnect", "limit_messages", maxPendingMessages, "limit_bytes", maxPendingBytes)
			r.mu.Unlock()
			return
		}
		r.pendingMessages = append(r.pendingMessages, msg)
		r.pendingBytes += message.size()
		ready := r.startDrainLocked()
		r.mu.Unlock()
		r.drainMessages(ready)
		return
	}
	var subs []subscription
	for pattern, psubs := range r.subs {
		if r.activeTopics[pattern] && mqttTopicMatch(pattern, topic) {
			subs = append(subs, psubs...)
		}
	}
	var machineStateSubs []machineStateSubscription
	for _, sub := range r.machineStateSubs {
		if r.activeTopics[sub.topic] && mqttTopicMatch(sub.topic, topic) {
			machineStateSubs = append(machineStateSubs, sub)
		}
	}
	r.mu.Unlock()

	payload := string(msg.Payload())
	for _, s := range subs {
		ctx, cancel := context.WithTimeout(context.Background(), signalWorkflowTimeout)
		err := r.tc.SignalWorkflow(ctx, s.workflowID, s.runID, s.signalName, payload)
		cancel()
		if err == nil {
			continue
		}

		var notFoundErr *serviceerror.NotFound
		if errors.As(err, &notFoundErr) {
			r.logger.Info("subscriber workflow not found, removing",
				"topic", topic,
				"workflow_id", s.workflowID,
				"signal_name", s.signalName,
			)
			r.deregister(s.signalName)
			if r.sc == nil {
				r.logger.Warn("signalstore unavailable, skipping MQTT signal removal",
					"topic", topic,
					"workflow_id", s.workflowID,
					"signal_name", s.signalName,
				)
				continue
			}
			removeCtx, removeCancel := context.WithTimeout(context.Background(), signalStoreTimeout)
			removeErr := r.sc.Remove(removeCtx, s.signalName)
			removeCancel()
			if removeErr != nil {
				r.logger.Error("failed to remove signal from signalstore",
					"topic", topic,
					"workflow_id", s.workflowID,
					"signal_name", s.signalName,
					"error", removeErr,
				)
			}
			continue
		}

		r.logger.Warn("transient error signaling subscriber, will retry on next message",
			"topic", topic,
			"workflow_id", s.workflowID,
			"signal_name", s.signalName,
			"error", err,
		)
	}

	ackMessage := true
	for _, sub := range machineStateSubs {
		baseContext := sub.dispatchContext
		if baseContext == nil {
			baseContext = context.Background()
		}
		err := r.startMachineStateWorkflowWithRetry(baseContext, sub, topic, msg.Payload())
		if err == nil {
			continue
		}
		r.logger.Warn("failed to start machine-state workflow",
			"topic", topic,
			"entrypoint", sub.entrypoint.Name(),
			"error", err,
		)
		var dispatchErr *machineStateDispatchError
		if errors.As(err, &dispatchErr) {
			// With manual acknowledgment, the broker retains this QoS 1 message
			// and redelivers it after a transient workflow dispatch failure.
			ackMessage = false
		}
	}

	r.mu.Lock()
	current := message.connection == r.connection
	if current && !ackMessage && (r.ackBarrier == 0 || message.sequence < r.ackBarrier) {
		r.ackBarrier = message.sequence
	}
	ackMessage = ackMessage && current && (r.ackBarrier == 0 || message.sequence < r.ackBarrier)
	r.mu.Unlock()
	if ackMessage {
		msg.Ack()
	}
}

// startMachineStateWorkflowWithRetry gives workflow-start failures a prompt,
// bounded retry without waiting for the MQTT connection to drop. Invalid
// events and non-failure states are not retried.
func (r *topicRegistry) startMachineStateWorkflowWithRetry(baseContext context.Context, sub machineStateSubscription, topic string, payload []byte) error {
	ctx, cancel := context.WithTimeout(baseContext, machineStateDispatchBudget)
	defer cancel()

	for attempt := 0; ; attempt++ {
		attemptCtx, attemptCancel := context.WithTimeout(ctx, machineStateDispatchAttemptTimeout)
		err := r.startMachineStateWorkflow(attemptCtx, sub, topic, payload)
		attemptCancel()
		if err == nil {
			return nil
		}

		var dispatchErr *machineStateDispatchError
		if !errors.As(err, &dispatchErr) || attempt == len(machineStateDispatchRetryDelays) {
			return err
		}

		delay := machineStateDispatchRetryDelays[attempt]
		r.logger.Warn("retrying machine-state workflow dispatch",
			"topic", topic,
			"entrypoint", sub.entrypoint.Name(),
			"attempt", attempt+2,
			"delay", delay,
			"error", err,
		)
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return err
		}
	}
}
