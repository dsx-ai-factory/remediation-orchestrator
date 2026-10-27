// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The notifier wrapper: raises and clears keyed pipeline conditions through
// the screentest module's deduplicated notification path
package touchless

import (
	"errors"
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// pipelineNotifier implements NotifierCapability over the screentest module
type pipelineNotifier struct {
	screentest screentestModule
	channel    string
}

var _ NotifierCapability = (*pipelineNotifier)(nil)

func newPipelineNotifier(module screentestModule, bindings pipelineBindings) *pipelineNotifier {
	return &pipelineNotifier{screentest: module, channel: bindings.notificationChannel}
}

// SendFailure is one condition the notifier could not send; its key lets the
// caller report and count it apart from the conditions that went through
type SendFailure struct {
	Key string
	Err error
}

// SendFailures is what Send returns when conditions failed: each names its
// key, so the caller reports and counts them one by one
type SendFailures struct {
	Failed []SendFailure
}

func (f *SendFailures) Error() string {
	errs := make([]error, len(f.Failed))
	for i, failure := range f.Failed {
		errs[i] = fmt.Errorf("send condition %s: %w", failure.Key, failure.Err)
	}
	return errors.Join(errs...).Error()
}

// Send raises or clears every condition in one activity under a key derived
// from what the condition is about — kind, phase, group — so a repeat dedups
// and a clear finds its raise. A refused condition never silences the rest;
// if the batch itself fails, every condition it carried failed
func (n *pipelineNotifier) Send(ctx workflow.Context, scope pipeline.ResolvedScope, pipelineRunID int64, conditions []NotificationCondition) error {
	var failures []SendFailure
	batch := make([]pipeline.PipelineNotification, 0, len(conditions))
	keys := make([]string, 0, len(conditions))
	for _, condition := range conditions {
		if condition.Kind == "" {
			failures = append(failures, SendFailure{condition.key(), fmt.Errorf("notification condition for phase %s carries no kind; refusing a producer bug", condition.Phase)})
			continue
		}
		disposition, classified := conditionDispositions[condition.Kind]
		if !classified {
			failures = append(failures, SendFailure{condition.key(), fmt.Errorf("notification condition kind %s has no notify/data-only disposition; refusing a producer bug", condition.Kind)})
			continue
		}
		status := pipeline.NotificationStatusNeedsAction
		if condition.Clearing() {
			status = pipeline.NotificationStatusResolved
		}
		// only a real domain label may associate with the domains summary
		domainName := ""
		if condition.groupIsDomain {
			domainName = condition.Group
		}
		key := condition.key()
		keys = append(keys, key)
		batch = append(batch, pipeline.PipelineNotification{
			Phase: string(condition.Phase), Condition: string(condition.Kind), Group: condition.Group,
			Hostnames: condition.Hostnames, Status: status, Reason: condition.Reason,
			Action: disposition.action, NotificationKey: key, DomainName: domainName,
		})
	}
	if len(batch) > 0 {
		if err := n.screentest.SendPipelineNotifications(ctx, n.channel, scope.Scope(), pipelineRunID, batch); err != nil {
			for _, key := range keys {
				failures = append(failures, SendFailure{key, err})
			}
		}
	}
	if len(failures) == 0 {
		return nil
	}
	return &SendFailures{Failed: failures}
}

// Standing reads the channel's raised keys back into conditions.
// parseConditionKey re-derives the kind and group from the key; a key the
// format cannot explain is another producer's and stays out rather than
// being mis-split
func (n *pipelineNotifier) Standing(ctx workflow.Context, scope pipeline.ResolvedScope) ([]NotificationCondition, error) {
	raised, err := n.screentest.ListRaisedPipelineNotifications(ctx, n.channel, scope.Scope())
	if err != nil {
		return nil, err
	}
	conditions := make([]NotificationCondition, 0, len(raised))
	for _, row := range raised {
		kind, group, parseErr := parseConditionKey(row.NotificationKey, pipeline.PhaseType(row.Phase))
		if parseErr != nil {
			continue
		}
		// a standing row carries no reason, since a reader needs the raised key
		// and the nodes it named
		conditions = append(conditions, raiseCondition(kind, pipeline.PhaseType(row.Phase), group, row.Hostnames, ""))
	}
	return conditions, nil
}
