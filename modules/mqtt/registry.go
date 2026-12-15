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
	"unicode/utf8"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const signalKind = "mqtt/on_topic"

const (
	subackMaxQoS  byte = 2
	subackFailure byte = 0x80
)

const (
	subscribeTimeout                   = 10 * time.Second
	forwardingAdmissionTimeout         = 10 * time.Second
	storeOperationTimeout              = 10 * time.Second
	machineStateDispatchBudget         = 10 * time.Second
	machineStateDispatchAttemptTimeout = 3 * time.Second
)

var machineStateDispatchRetryDelays = [...]time.Duration{200 * time.Millisecond, 500 * time.Millisecond}

type topicRegistry struct {
	mu                           sync.RWMutex
	subs                         map[string][]forwardingRecipient
	machineStateSubs             map[string]machineStateSubscription
	brokerTopics                 map[string]bool
	client                       pahomqtt.Client
	tc                           client.Client
	sc                           signalstore.Client
	tenantExecutor               *workflowexec.TenantExecutor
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
		subs:             make(map[string][]forwardingRecipient),
		machineStateSubs: make(map[string]machineStateSubscription),
		brokerTopics:     make(map[string]bool),
		client:           mqttClient,
		tc:               tc,
		sc:               sc,
		// Correlate one activity's registry without exposing connection settings.
		logger:                       logger.With("registry", uuid.NewString()),
		machineStateDispatchAttempts: dispatchAttempts,
	}, nil
}

func (r *topicRegistry) rebuildFromStore(ctx context.Context) error {
	if r.sc == nil {
		return errors.New("mqtt signalstore client is nil")
	}

	getCtx, cancelGet := context.WithTimeout(ctx, storeOperationTimeout)
	signals, err := r.sc.Get(getCtx, signalstore.WithKind(signalKind))
	cancelGet()
	if err != nil {
		return err
	}

	// An unchanged waiter was already verified in this activity. Discovery
	// reads the store, but describes only new waiters instead of making one
	// Temporal RPC per existing waiter on every pass.
	r.mu.RLock()
	type knownSubscription struct {
		forwardingRecipient
		topic string
	}
	known := make(map[string]knownSubscription)
	for topic, subs := range r.subs {
		for _, sub := range subs {
			known[sub.SignalName] = knownSubscription{forwardingRecipient: sub, topic: topic}
		}
	}
	r.mu.RUnlock()

	var registered int
	seen := make(map[string]struct{}, len(signals))
	var rebuildErrs []error
	for _, sig := range signals {
		topic, _ := sig.Metadata["topic"].(string)
		if !validMQTTFilter(topic) {
			r.logger.Warn("skipping invalid stored MQTT filter", "signal_id", sig.ID.String(), "topic_bytes", len(topic))
			continue
		}
		if current, ok := known[sig.ID.String()]; ok && current.WorkflowID == sig.WorkflowID && current.RunID == sig.RunID && current.topic == topic {
			seen[sig.ID.String()] = struct{}{}
			registered++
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
			removeCtx, cancelRemove := context.WithTimeout(ctx, storeOperationTimeout)
			removeErr := r.sc.Remove(removeCtx, sig.ID.String())
			cancelRemove()
			if err := ctx.Err(); err != nil {
				return err
			}
			if removeErr != nil {
				r.logger.Warn("failed to remove stale MQTT signal",
					"signal_id", sig.ID.String(),
					"workflow_id", sig.WorkflowID,
					"topic", topic,
					"error", removeErr,
				)
			}
			continue
		}

		r.register(topic, sig.WorkflowID, sig.RunID, sig.ID.String())
		seen[sig.ID.String()] = struct{}{}
		registered++
	}

	// Signalstore is the authority for waiter lifetime. A collector retains
	// no topic registrations beyond its own activity window.
	if len(rebuildErrs) == 0 {
		r.mu.Lock()
		for topic, subs := range r.subs {
			kept := slices.DeleteFunc(subs, func(sub forwardingRecipient) bool {
				_, exists := seen[sub.SignalName]
				return !exists
			})
			if len(kept) == 0 {
				delete(r.subs, topic)
			} else {
				r.subs[topic] = kept
			}
		}
		r.mu.Unlock()
	}
	r.logger.Debug("rebuilt MQTT subscriptions from signalstore",
		"total_signals", len(signals),
		"registered", registered,
	)
	return errors.Join(rebuildErrs...)
}

func (r *topicRegistry) register(topic, workflowID, runID, signalName string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, s := range r.subs[topic] {
		if s.SignalName == signalName {
			return
		}
	}

	r.subs[topic] = append(r.subs[topic], forwardingRecipient{
		WorkflowID: workflowID,
		RunID:      runID,
		SignalName: signalName,
	})
}

func (r *topicRegistry) brokerTopicsSnapshot() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	topics := make([]string, 0, len(r.brokerTopics))
	for topic := range r.brokerTopics {
		topics = append(topics, topic)
	}
	slices.Sort(topics)
	return topics
}

func (r *topicRegistry) reconcileBrokerSession(ctx context.Context, previousTopics []string, sessionPresent bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	if r.client == nil {
		r.mu.Unlock()
		return nil
	}
	if previousTopics != nil || !sessionPresent {
		r.brokerTopics = make(map[string]bool)
		if sessionPresent {
			for _, topic := range previousTopics {
				if validMQTTFilter(topic) {
					r.brokerTopics[topic] = false
				}
			}
		}
	}
	wantedTopics := r.topicsLocked()
	wanted := make(map[string]struct{}, len(wantedTopics))
	for _, topic := range wantedTopics {
		wanted[topic] = struct{}{}
	}
	var removed []string
	for topic := range r.brokerTopics {
		if _, ok := wanted[topic]; !ok {
			// Keep the key until UNSUBACK. A failed removal may still need
			// cleanup on the next connection or a renewed SUBSCRIBE here.
			r.brokerTopics[topic] = false
			removed = append(removed, topic)
		}
	}
	var added []string
	for _, topic := range wantedTopics {
		if !r.brokerTopics[topic] {
			added = append(added, topic)
		}
	}
	r.mu.Unlock()

	slices.Sort(removed)
	slices.Sort(added)
	var failures []error
	for _, topic := range removed {
		if err := r.unsubscribe(ctx, topic); err != nil {
			failures = append(failures, err)
		}
	}
	for _, topic := range added {
		if err := r.subscribe(ctx, topic); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (r *topicRegistry) setClient(c pahomqtt.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.client = c
	r.brokerTopics = make(map[string]bool)
}

func (r *topicRegistry) subscriberCount(topic string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.subs[topic])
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

func (r *topicRegistry) subscribe(ctx context.Context, topic string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validMQTTFilter(topic) {
		r.mu.Lock()
		delete(r.brokerTopics, topic)
		r.mu.Unlock()
		r.logger.Warn("skipping invalid MQTT subscription filter", "topic_bytes", len(topic))
		return nil
	}
	// The broker may install the filter before we receive SUBACK. Keep a
	// cleanup hint across cancellation, timeouts and reconnects.
	r.mu.Lock()
	r.brokerTopics[topic] = false
	r.mu.Unlock()
	// A single default publish handler avoids duplicate delivery when MQTT wildcard subscriptions overlap.
	token := r.client.Subscribe(topic, 1, nil)
	select {
	case <-token.Done():
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(subscribeTimeout):
		return fmt.Errorf("mqtt subscribe to %q: timed out after %s", topic, subscribeTimeout)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := token.Error(); err != nil {
		return fmt.Errorf("mqtt subscribe to %q: %w", topic, err)
	}
	// Paho reports a rejected SUBACK in Result, without setting Token.Error.
	result, ok := token.(interface{ Result() map[string]byte })
	if !ok {
		return fmt.Errorf("mqtt subscribe to %q: missing broker grant result", topic)
	}
	grants := result.Result()
	if len(grants) != 1 {
		return fmt.Errorf("mqtt subscribe to %q: expected one broker grant, got %d", topic, len(grants))
	}
	var granted byte
	for _, code := range grants {
		granted = code
	}
	if granted == subackFailure {
		r.logger.Warn("MQTT subscription rejected by broker", "topic", topic)
		return nil
	}
	if granted > subackMaxQoS {
		return fmt.Errorf("mqtt subscribe to %q: unexpected broker grant code 0x%02x", topic, granted)
	}
	r.mu.Lock()
	r.brokerTopics[topic] = true
	r.mu.Unlock()
	r.logger.Info("subscribed to MQTT topic", "topic", topic)
	return nil
}

func (r *topicRegistry) unsubscribe(ctx context.Context, topic string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.client == nil {
		return nil
	}
	token := r.client.Unsubscribe(topic)
	select {
	case <-token.Done():
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(subscribeTimeout):
		r.logger.Warn("MQTT unsubscribe timed out", "topic", topic)
		return fmt.Errorf("mqtt unsubscribe from %q: timed out", topic)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := token.Error(); err != nil {
		r.logger.Warn("MQTT unsubscribe failed", "topic", topic, "error", err)
		return fmt.Errorf("mqtt unsubscribe from %q: %w", topic, err)
	}
	r.mu.Lock()
	delete(r.brokerTopics, topic)
	r.mu.Unlock()
	r.logger.Info("unsubscribed from MQTT topic", "topic", topic)
	return nil
}

func validMQTTFilter(topic string) bool {
	if len(topic) == 0 || len(topic) > 65535 || !utf8.ValidString(topic) || strings.ContainsRune(topic, 0) {
		return false
	}
	parts := strings.Split(topic, "/")
	for i, part := range parts {
		if strings.ContainsAny(part, "+#") && part != "+" && (part != "#" || i != len(parts)-1) {
			return false
		}
	}
	return true
}

func mqttTopicMatch(pattern, topic string) bool {
	if !validMQTTFilter(pattern) {
		return false
	}
	if strings.HasPrefix(topic, "$") && (strings.HasPrefix(pattern, "#") || strings.HasPrefix(pattern, "+")) {
		return false
	}
	patternParts := strings.Split(pattern, "/")
	topicParts := strings.Split(topic, "/")

	for i, p := range patternParts {
		if p == "#" {
			return i == len(patternParts)-1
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

func (r *topicRegistry) subscribersForDelivery(ctx context.Context, topic string) ([]forwardingRecipient, error) {
	r.mu.RLock()
	known := make(map[string]forwardingRecipient)
	for pattern, subs := range r.subs {
		if mqttTopicMatch(pattern, topic) {
			for _, sub := range subs {
				known[sub.SignalName] = sub
			}
		}
	}
	r.mu.RUnlock()
	signals, err := r.sc.Get(ctx, signalstore.WithKind(signalKind))
	if err != nil {
		return nil, err
	}
	subs := make([]forwardingRecipient, 0)
	for _, sig := range signals {
		pattern, _ := sig.Metadata["topic"].(string)
		if !mqttTopicMatch(pattern, topic) {
			continue
		}
		if sub, ok := known[sig.ID.String()]; ok && sub.WorkflowID == sig.WorkflowID && sub.RunID == sig.RunID {
			subs = append(subs, sub)
			continue
		}
		desc, describeErr := r.tc.DescribeWorkflowExecution(ctx, sig.WorkflowID, sig.RunID)
		if describeErr != nil {
			var notFound *serviceerror.NotFound
			if errors.As(describeErr, &notFound) {
				continue
			}
			return nil, describeErr
		}
		if desc == nil || desc.WorkflowExecutionInfo == nil || desc.WorkflowExecutionInfo.Status != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
			continue
		}
		subs = append(subs, forwardingRecipient{WorkflowID: sig.WorkflowID, RunID: sig.RunID, SignalName: sig.ID.String()})
	}
	return subs, ctx.Err()
}

// acceptMessage captures current recipients and waits for Temporal to accept
// their delivery obligation before the broker message is acknowledged.
func (r *topicRegistry) acceptMessage(baseContext context.Context, topic string, body []byte) bool {
	payload := string(body)
	lookupCtx, lookupCancel := context.WithTimeout(baseContext, storeOperationTimeout)
	subs, lookupErr := r.subscribersForDelivery(lookupCtx, topic)
	lookupCancel()
	if lookupErr != nil {
		r.logger.Warn("cannot resolve MQTT recipients; leaving message unacknowledged", "topic", topic, "payload_bytes", len(body), "error", lookupErr)
		return false
	}
	r.mu.RLock()
	var machineStateSubs []machineStateSubscription
	for _, sub := range r.machineStateSubs {
		if mqttTopicMatch(sub.topic, topic) {
			machineStateSubs = append(machineStateSubs, sub)
		}
	}
	r.mu.RUnlock()

	if len(subs) != 0 {
		message := forwardingMessage{Topic: topic, Payload: payload, Recipients: subs}
		size, err := forwardingCheckpointSize(nil, message)
		if err != nil {
			r.logger.Warn("cannot size MQTT forwarding; leaving message unacknowledged", "topic", topic, "payload_bytes", len(body), "error", err)
			return false
		}
		if size > maxForwardingCheckpointBytes {
			r.logger.Warn("MQTT forwarding envelope exceeds checkpoint; skipping on_topic delivery", "topic", topic, "payload_bytes", len(body), "checkpoint_bytes", size, "recipients", len(subs))
		} else {
			ctx, cancel := context.WithTimeout(baseContext, forwardingAdmissionTimeout)
			err := r.acceptForwarding(ctx, message)
			cancel()
			if err != nil {
				r.logger.Warn("failed to admit MQTT forwarding; leaving message unacknowledged", "topic", topic, "payload_bytes", len(body), "error", err)
				return false
			}
			r.logger.Info("MQTT forwarding accepted", "topic", topic, "payload_bytes", len(body), "recipients", len(subs))
		}
	}

	for _, sub := range machineStateSubs {
		if baseContext.Err() != nil {
			return false
		}
		err := r.startMachineStateWorkflowWithRetry(baseContext, sub, topic, body)
		if err == nil {
			continue
		}
		r.logger.Warn("failed to start machine-state workflow",
			"topic", topic,
			"payload_bytes", len(body),
			"script", sub.entrypoint.ScriptName(),
			"entrypoint", sub.entrypoint.Name(),
			"error", err,
		)
		if baseContext.Err() != nil {
			return false
		}
	}

	return true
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
