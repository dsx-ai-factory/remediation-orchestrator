// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"fmt"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
)

const (
	subscriptionLifetime = 30 * time.Second
	maxPendingMessages   = 1024
	maxPendingBytes      = 8 << 20
)

type connectionMessage struct {
	pahomqtt.Message
	connection uint64
	sequence   uint64
}

func (m *connectionMessage) size() int { return len(m.Topic()) + len(m.Payload()) }

type subscriptionAttempt struct {
	done       chan struct{}
	cancel     chan struct{}
	generation uint64
	expiry     *time.Timer
	err        error
}

func (r *topicRegistry) invalidateAttemptLocked(topic string) {
	delete(r.activeTopics, topic)
	delete(r.rejectedTopics, topic)
	if attempt := r.attempts[topic]; attempt != nil {
		close(attempt.cancel)
		delete(r.attempts, topic)
	}
}

func (r *topicRegistry) resetSubscriptionsLocked() {
	r.generation++
	for topic := range r.attempts {
		r.invalidateAttemptLocked(topic)
	}
	clear(r.activeTopics)
	clear(r.rejectedTopics)
}

// subscribeLocked releases the registry lock so incoming packets cannot block SUBACK processing.
func (r *topicRegistry) subscribeLocked(topic string) error {
	attempt := r.attempts[topic]
	if attempt == nil {
		if !r.beginCallback() {
			return fmt.Errorf("mqtt subscribe to %q: registry is closing", topic)
		}
		attempt = &subscriptionAttempt{done: make(chan struct{}), cancel: make(chan struct{}), generation: r.generation, expiry: time.NewTimer(subscriptionLifetime)}
		r.attempts[topic] = attempt
		delete(r.rejectedTopics, topic)
		go r.completeSubscription(r.client, topic, attempt)
	}
	wait := r.subscriptionWait
	r.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	var err error
	select {
	case <-attempt.done:
		err = attempt.err
	case <-timer.C:
		// A timeout does not cancel Paho's operation; its worker still observes late completion.
		err = fmt.Errorf("mqtt subscribe to %q: timed out after %s", topic, wait)
	}
	r.mu.Lock()
	if err == nil && (r.generation != attempt.generation || !r.activeTopics[topic]) {
		err = fmt.Errorf("mqtt subscribe to %q: subscription superseded", topic)
	}
	if err != nil {
		r.logger.Warn("MQTT subscribe failed", "topic", topic, "error", err)
	}
	return err
}

func (r *topicRegistry) completeSubscription(c pahomqtt.Client, topic string, attempt *subscriptionAttempt) {
	// Subscription completion can deliver buffered messages after the original callback returns.
	defer r.callbacks.Done()
	defer attempt.expiry.Stop()
	// A single default handler prevents duplicate delivery for overlapping filters.
	token := c.Subscribe(topic, 1, nil)
	var err error
	select {
	case <-attempt.cancel:
		err = fmt.Errorf("mqtt subscribe to %q: subscription superseded", topic)
	case <-token.Done():
		err = subscriptionResult(topic, token)
	case <-attempt.expiry.C:
		err = fmt.Errorf("mqtt subscribe to %q: no SUBACK within %s", topic, subscriptionLifetime)
	}
	r.mu.Lock()
	if r.client != c || r.generation != attempt.generation || r.attempts[topic] != attempt || r.topicSubscriptionCountLocked(topic) == 0 {
		err = fmt.Errorf("mqtt subscribe to %q: subscription superseded", topic)
	} else {
		delete(r.attempts, topic)
		if err == nil {
			r.activeTopics[topic] = true
			r.logger.Info("subscribed to MQTT topic", "topic", topic)
		} else {
			r.rejectedTopics[topic] = true
			r.logger.Warn("MQTT subscribe failed", "topic", topic, "error", err)
		}
	}
	attempt.err = err
	close(attempt.done)
	ready := r.startDrainLocked()
	r.mu.Unlock()
	r.drainMessages(ready)
}

func (r *topicRegistry) startDrainLocked() []pahomqtt.Message {
	if r.drainingMessages {
		return nil
	}
	ready := r.readyMessagesLocked()
	r.drainingMessages = len(ready) > 0
	return ready
}

func (r *topicRegistry) drainMessages(ready []pahomqtt.Message) {
	// One drainer preserves receive order across all filters, including PUBACK order.
	for len(ready) > 0 {
		r.deliverMessage(ready[0], true)
		r.mu.Lock()
		ready = r.readyMessagesLocked()
		r.drainingMessages = len(ready) > 0
		r.mu.Unlock()
	}
}

// beginConnection runs synchronously before dialing, before Paho can deliver queued publishes.
func (r *topicRegistry) beginConnection() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.beginConnectionLocked()
}

func (r *topicRegistry) beginConnectionLocked() {
	r.connection++
	r.nextMessage = 0
	r.ackBarrier = 0
	r.resetSubscriptionsLocked()
	// The persistent broker session owns unacknowledged QoS 1 messages and will replay them.
	clear(r.pendingMessages)
	r.pendingMessages = nil
	r.pendingBytes = 0
}

func subscriptionResult(topic string, token pahomqtt.Token) error {
	if err := token.Error(); err != nil {
		return fmt.Errorf("mqtt subscribe to %q: %w", topic, err)
	}
	// Paho completes rejected SUBACKs without setting Token.Error().
	result, ok := token.(interface{ Result() map[string]byte })
	if !ok {
		return fmt.Errorf("mqtt subscribe to %q: SUBACK result unavailable", topic)
	}
	code, ok := result.Result()[topic]
	if !ok {
		return fmt.Errorf("mqtt subscribe to %q: missing SUBACK result", topic)
	}
	if code > 2 {
		return fmt.Errorf("mqtt subscribe to %q: broker rejected subscription (SUBACK 0x%02x)", topic, code)
	}
	return nil
}

func (r *topicRegistry) messagePendingLocked(topic string) bool {
	for pattern := range r.subs {
		if !r.activeTopics[pattern] && !r.rejectedTopics[pattern] && mqttTopicMatch(pattern, topic) {
			return true
		}
	}
	for _, sub := range r.machineStateSubs {
		if !r.activeTopics[sub.topic] && !r.rejectedTopics[sub.topic] && mqttTopicMatch(sub.topic, topic) {
			return true
		}
	}
	return false
}

func (r *topicRegistry) readyMessagesLocked() []pahomqtt.Message {
	if len(r.pendingMessages) == 0 {
		return nil
	}
	msg := r.pendingMessages[0]
	message := msg.(*connectionMessage)
	if message.connection == r.connection && (r.ackBarrier == 0 || message.sequence < r.ackBarrier) && r.messagePendingLocked(msg.Topic()) {
		return nil
	}
	r.pendingMessages[0] = nil
	r.pendingMessages = r.pendingMessages[1:]
	r.pendingBytes -= msg.(*connectionMessage).size()
	return []pahomqtt.Message{msg}
}
