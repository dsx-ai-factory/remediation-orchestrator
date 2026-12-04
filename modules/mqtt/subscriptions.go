// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"fmt"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
)

type subscriptionAttempt struct {
	done       chan struct{}
	cancel     chan struct{}
	generation uint64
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
		attempt = &subscriptionAttempt{done: make(chan struct{}), cancel: make(chan struct{}), generation: r.generation}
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
	// A single default handler prevents duplicate delivery for overlapping filters.
	token := c.Subscribe(topic, 1, nil)
	var err error
	select {
	case <-attempt.cancel:
		err = fmt.Errorf("mqtt subscribe to %q: subscription superseded", topic)
	case <-token.Done():
		err = subscriptionResult(topic, token)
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
	var ready []pahomqtt.Message
	if !r.drainingMessages {
		ready = r.readyMessagesLocked()
		r.drainingMessages = len(ready) > 0
	}
	r.mu.Unlock()
	// A single drainer keeps queued messages ahead of later arrivals without blocking Paho callbacks.
	for len(ready) > 0 {
		for _, msg := range ready {
			r.deliverMessage(msg, true)
		}
		r.mu.Lock()
		ready = r.readyMessagesLocked()
		r.drainingMessages = len(ready) > 0
		r.mu.Unlock()
	}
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
	var ready []pahomqtt.Message
	pending := r.pendingMessages[:0]
	for _, msg := range r.pendingMessages {
		if r.messagePendingLocked(msg.Topic()) {
			pending = append(pending, msg)
		} else {
			ready = append(ready, msg)
		}
	}
	clear(r.pendingMessages[len(pending):])
	r.pendingMessages = pending
	return ready
}
