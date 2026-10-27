// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the notifier wrapper: key derivation, raise/clear symmetry, and
// scope threading
package touchless

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func TestNotifierSendsRaiseAndClear(t *testing.T) {
	fake := &fakeScreentest{}
	notifier := newPipelineNotifier(fake, validBindings())

	err := notifier.Send(nil, liveScope(t), 42, []NotificationCondition{
		raiseCondition(conditionGroupNeedsReview, pipeline.PhaseSNST, "d1", []string{"n1"}, "blocked"),
		clearCondition(conditionGroupNeedsReview, pipeline.PhaseSNST, "d2"),
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(fake.notifications) != 2 {
		t.Fatalf("notifications = %d, want 2", len(fake.notifications))
	}
	raise, clear := fake.notifications[0], fake.notifications[1]
	if raise.Status != pipeline.NotificationStatusNeedsAction || len(raise.Hosts) != 1 {
		t.Errorf("raise = %+v, want NEEDS_ACTION with its nodes", raise)
	}
	if clear.Status != pipeline.NotificationStatusResolved || len(clear.Hosts) != 0 {
		t.Errorf("clear = %+v, want RESOLVED with no nodes", clear)
	}
	// the two conditions differ only by group, so their keys must differ or
	// one group's clear would resolve the other's raise
	if raise.Key == clear.Key {
		t.Errorf("keys collide across groups: %q", raise.Key)
	}
	if raise.Channel != validBindings().notificationChannel || raise.Scope != liveScope(t).Scope() || raise.RunID != 42 {
		t.Errorf("send header = %+v, want the configured channel and the caller's scope/run", raise)
	}
	if raise.TestName != string(conditionGroupNeedsReview) || raise.Group != "d1" {
		t.Errorf("condition fields = %+v, want the kind and the group carried as themselves", raise)
	}
	// nothing vouched that "d1" is a domain, so no domains-summary association
	if raise.Domain != "" {
		t.Errorf("domain = %q, want empty without the flush's domain stamp", raise.Domain)
	}
}

// a flush of many notices is one activity, however many conditions it carries
func TestNotifierSendsEveryConditionInOneActivity(t *testing.T) {
	fake := &fakeScreentest{}
	var conditions []NotificationCondition
	for i := range 20 {
		conditions = append(conditions, raiseCondition(conditionGroupNeedsReview, pipeline.PhaseSNST, fmt.Sprintf("d%d", i), []string{"n1"}, ""))
	}
	if err := newPipelineNotifier(fake, validBindings()).Send(nil, liveScope(t), 1, conditions); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if fake.sendActivityCalls != 1 || len(fake.notifications) != len(conditions) {
		t.Errorf("activities = %d, notifications = %d, want one activity carrying all %d", fake.sendActivityCalls, len(fake.notifications), len(conditions))
	}
}

// a refused condition is reported under its own key while the valid ones
// still go out in the same activity
func TestNotifierReportsRefusalByKeyAndSendsTheRest(t *testing.T) {
	fake := &fakeScreentest{}
	err := newPipelineNotifier(fake, validBindings()).Send(nil, liveScope(t), 1, []NotificationCondition{
		raiseCondition(conditionGroupNeedsReview, pipeline.PhaseSNST, "d1", []string{"n1"}, ""),
		{Phase: pipeline.PhaseSNST},
	})
	var failures *SendFailures
	if !errors.As(err, &failures) || len(failures.Failed) != 1 {
		t.Fatalf("Send = %v, want one keyed failure", err)
	}
	if len(fake.notifications) != 1 || fake.sendActivityCalls != 1 {
		t.Errorf("notifications = %d in %d activities, want the valid one sent once", len(fake.notifications), fake.sendActivityCalls)
	}
}

func TestNotifierRefusesKindlessCondition(t *testing.T) {
	fake := &fakeScreentest{}
	err := newPipelineNotifier(fake, validBindings()).Send(nil, liveScope(t), 1, []NotificationCondition{{Phase: pipeline.PhaseSNST}})
	if err == nil || !strings.Contains(err.Error(), "kind") {
		t.Errorf("kindless condition = %v, want a refusal naming the missing kind", err)
	}
	if len(fake.notifications) != 0 {
		t.Errorf("a kindless condition was sent: %+v", fake.notifications)
	}
}

// conditions are independent keys, so a failed send must not silence the
// rest: every condition is attempted and the failures come back joined
func TestNotifierAttemptsEveryConditionAndJoinsFailures(t *testing.T) {
	fake := &fakeScreentest{notifyErr: errBoom}
	err := newPipelineNotifier(fake, validBindings()).Send(nil, liveScope(t), 1, []NotificationCondition{
		raiseCondition(conditionGroupNeedsReview, pipeline.PhaseSNST, "", []string{"n1"}, ""),
		raiseCondition(conditionParticipantOverdue, pipeline.PhaseSNST, "", []string{"n2"}, ""),
	})
	if err == nil {
		t.Error("send errors were swallowed")
	}
	if !strings.Contains(err.Error(), string(conditionGroupNeedsReview)) || !strings.Contains(err.Error(), string(conditionParticipantOverdue)) {
		t.Errorf("joined error = %v, want both conditions' failures", err)
	}
}

// only a condition the flush stamped as domain-grouped associates with the
// domains summary; the group label itself always travels
func TestNotifierAssociatesDomainsOnlyWhenStamped(t *testing.T) {
	fake := &fakeScreentest{}
	err := newPipelineNotifier(fake, validBindings()).Send(nil, liveScope(t), 7, []NotificationCondition{
		{Kind: conditionGroupNeedsReview, Phase: pipeline.PhaseSNST, Group: "dom1", Hostnames: []string{"n1"}, groupIsDomain: true},
		{Kind: conditionGroupNeedsReview, Phase: pipeline.PhaseSNST, Group: "n2", Hostnames: []string{"n2"}},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(fake.notifications) != 2 {
		t.Fatalf("notifications = %d, want 2", len(fake.notifications))
	}
	if fake.notifications[0].Domain != "dom1" || fake.notifications[0].Group != "dom1" {
		t.Errorf("stamped condition = %+v, want the group associated as a domain", fake.notifications[0])
	}
	if fake.notifications[1].Domain != "" || fake.notifications[1].Group != "n2" {
		t.Errorf("unstamped condition = %+v, want the group carried but no domain association", fake.notifications[1])
	}
}

// the allDispositions-style sync: a new kind cannot land without declaring
// whether operators hear about it, and a notified kind without an action
// sentence would post a raise nobody knows how to act on
func TestConditionDispositionsCoverEveryKind(t *testing.T) {
	for _, kind := range allConditionKinds {
		disposition, classified := conditionDispositions[kind]
		if !classified {
			t.Errorf("condition kind %s has no notify/data-only disposition entry", kind)
			continue
		}
		if disposition.notified && disposition.action == "" {
			t.Errorf("notified condition kind %s carries no action sentence", kind)
		}
		if !disposition.notified && disposition.action != "" {
			t.Errorf("data-only condition kind %s carries an action sentence nobody renders", kind)
		}
	}
	if len(conditionDispositions) != len(allConditionKinds) {
		t.Errorf("disposition map carries %d entries for %d kinds; an entry names a kind outside the vocabulary", len(conditionDispositions), len(allConditionKinds))
	}
}

// keeping a data-only kind out of the notifier's Send is the flush's job
// (it never calls Send for one); Send itself still threads a notified
// kind's action sentence through unchanged
func TestNotifierThreadsAction(t *testing.T) {
	fake := &fakeScreentest{}
	err := newPipelineNotifier(fake, validBindings()).Send(nil, liveScope(t), 3, []NotificationCondition{
		{Kind: conditionInsufficientNodes, Phase: pipeline.PhaseSNST, Hostnames: []string{"n2"}, Reason: "below quorum"},
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(fake.notifications) != 1 {
		t.Fatalf("notifications = %+v, want the notified kind sent", fake.notifications)
	}
	sent := fake.notifications[0]
	if sent.TestName != string(conditionInsufficientNodes) || sent.Action != conditionDispositions[conditionInsufficientNodes].action {
		t.Errorf("sent = %+v, want the insufficient-nodes raise carrying its action sentence", sent)
	}
}

func TestNotifierRefusesUnclassifiedKind(t *testing.T) {
	fake := &fakeScreentest{}
	err := newPipelineNotifier(fake, validBindings()).Send(nil, liveScope(t), 1, []NotificationCondition{
		{Kind: "made_up_kind", Phase: pipeline.PhaseSNST, Hostnames: []string{"n1"}},
	})
	if err == nil || !strings.Contains(err.Error(), "made_up_kind") {
		t.Errorf("unclassified kind = %v, want a refusal naming it", err)
	}
	if len(fake.notifications) != 0 {
		t.Errorf("an unclassified kind was sent: %+v", fake.notifications)
	}
}

// Standing re-derives each raised row's kind and group from the key this
// wrapper minted — kind/phase/group — and drops a key the format cannot
// explain rather than mis-splitting another producer's
func TestNotifierStandingParsesKeys(t *testing.T) {
	fake := &fakeScreentest{raisedNotifications: []pipeline.RaisedPipelineNotification{
		{NotificationKey: "group_needs_review/SNST/dom1", Phase: "SNST"},
		{NotificationKey: "insufficient_nodes/SNST/dom/with/slashes", Phase: "SNST"},
		{NotificationKey: "foreign-producer-key", Phase: "SNST"},
		{NotificationKey: "group_needs_review/MNST/dom1", Phase: "SNST"},
	}}
	standing, err := newPipelineNotifier(fake, validBindings()).Standing(nil, liveScope(t))
	if err != nil {
		t.Fatalf("Standing: %v", err)
	}
	if len(standing) != 2 {
		t.Fatalf("standing = %+v, want the two keys the format explains", standing)
	}
	if standing[0].Kind != conditionGroupNeedsReview || standing[0].Group != "dom1" ||
		standing[0].Phase != pipeline.PhaseSNST {
		t.Errorf("standing[0] = %+v, want the review raise's kind, group, and phase reconstructed", standing[0])
	}
	if standing[1].Kind != conditionInsufficientNodes || standing[1].Group != "dom/with/slashes" {
		t.Errorf("standing[1] = %+v, want the group recovered even across slashes", standing[1])
	}
}
