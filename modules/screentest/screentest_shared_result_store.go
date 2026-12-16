// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// PublishSharedResultStoreDispatch streams a complete 3.x dispatch document when
// shared result-store publishing is configured.
func (m *Module) PublishSharedResultStoreDispatch(ctx workflow.Context, document *scriptrt.File) error {
	if m.sharedResultStore == nil {
		return nil
	}
	return m.sharedResultStore.PublishDispatch(ctx, document)
}

// PublishSharedResultStoreRecord streams a complete 3.x decision record when
// shared result-store publishing is configured.
func (m *Module) PublishSharedResultStoreRecord(ctx workflow.Context, document *scriptrt.File) error {
	if m.sharedResultStore == nil {
		return nil
	}
	return m.sharedResultStore.PublishRecord(ctx, document)
}

// SharedResultStoreConfigured reports whether a shared result store is
// configured, as recorded for this workflow.
func (m *Module) SharedResultStoreConfigured(ctx workflow.Context) (bool, error) {
	if m.sharedResultStore == nil {
		return false, nil
	}
	return m.sharedResultStore.Configured(ctx)
}

// DecideSharedResultStoreFitness asks the shared result store to decide and
// keep the subject's fitness under the kept policy. Unlike the publish methods,
// it fails with sharedresultstore.ErrNotConfigured when no store is configured:
// the spec asked for a decision, so skipping it would read as success. With
// the envelope format it publishes a subject event naming the policy
// instead, which carries the sender and its message.
func (m *Module) DecideSharedResultStoreFitness(ctx workflow.Context, sender sharedresultstore.EventSender, message, policyID, policyVersion string, subject sharedresultstore.FitnessSubject) (sharedresultstore.FitnessDecision, error) {
	if m.sharedResultStore == nil {
		return sharedresultstore.FitnessDecision{}, sharedresultstore.ErrNotConfigured
	}
	return m.sharedResultStore.DecideFitness(ctx, sender, message, policyID, policyVersion, subject)
}
