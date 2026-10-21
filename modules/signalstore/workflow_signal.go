// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package signalstore

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	internalsignalstore "github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
)

const maxStarlarkWaiters = 50

// WorkflowSignal is a tenant-scoped durable waiter returned by query.
type WorkflowSignal struct {
	SignalName string         `json:"signal_name"`
	WorkflowID string         `json:"workflow_id"`
	RunID      string         `json:"run_id"`
	Metadata   map[string]any `json:"metadata"`
}

// Attrs exposes only the values a private matching script needs.
func (s *WorkflowSignal) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"signal_name": scriptrt.MakeStarValue("The durable waiter ID and Temporal signal name.", s.SignalName),
		"metadata":    scriptrt.MakeStarValue("Matching metadata supplied during registration.", s.Metadata),
	}
}

func (m *Module) register(ctx workflow.Context, kind string, metadata map[string]any) (string, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return "", fmt.Errorf("signalstore: kind is required")
	}
	info := workflow.GetInfo(ctx)
	var signalName string
	if err := workflow.SideEffect(ctx, func(workflow.Context) any {
		return uuid.NewString()
	}).Get(&signalName); err != nil {
		return "", fmt.Errorf("signalstore: generate replay-stable signal name: %w", err)
	}
	result, err := m.createSignalFn(ctx, createSignalArgs{
		CreatePollerSignalArgs: CreatePollerSignalArgs{Metadata: metadata},
		SignalName:             signalName,
		WorkflowID:             info.WorkflowExecution.ID,
		RunID:                  info.WorkflowExecution.RunID,
		Kind:                   kind,
	}).Get(ctx)
	if err != nil {
		return "", fmt.Errorf("signalstore: register waiter: %w", err)
	}
	return result.SignalName, nil
}

func (m *Module) wait(ctx workflow.Context, signalName, timeout string) (err error) {
	signalName = strings.TrimSpace(signalName)
	if signalName == "" {
		return fmt.Errorf("signalstore: signal_name is required")
	}
	var duration time.Duration
	if timeout != "" {
		duration, err = time.ParseDuration(timeout)
		if err != nil || duration <= 0 {
			return fmt.Errorf("signalstore: timeout must be a positive duration")
		}
	}
	defer func() {
		cleanupCtx, _ := workflow.NewDisconnectedContext(ctx)
		_, cleanupErr := m.removeSignalFn(cleanupCtx, RemoveSignalArgs{SignalName: signalName}).Get(cleanupCtx)
		if cleanupErr != nil && err == nil {
			err = fmt.Errorf("signalstore: remove waiter: %w", cleanupErr)
		}
	}()

	channel := workflow.GetSignalChannel(ctx, signalName)
	if duration == 0 {
		if err := workflow.Await(ctx, func() bool { return channel.Len() > 0 }); err != nil {
			return err
		}
	} else {
		ready, waitErr := workflow.AwaitWithTimeout(ctx, duration, func() bool { return channel.Len() > 0 })
		if waitErr != nil {
			return waitErr
		}
		if !ready {
			return fmt.Errorf("signalstore: wait timed out")
		}
	}
	if !channel.ReceiveAsync(nil) {
		return fmt.Errorf("signalstore: waiter became unavailable")
	}
	return nil
}

func (m *Module) query(ctx workflow.Context, kind string) ([]*WorkflowSignal, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		return nil, fmt.Errorf("signalstore: kind is required")
	}
	result, err := m.querySignalsFn(ctx, querySignalsArgs{
		Kinds:          []string{kind},
		PageSize:       maxStarlarkWaiters + 1,
		NoAttemptLimit: true,
	}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("signalstore: query waiters: %w", err)
	}
	if len(result.Signals) > maxStarlarkWaiters {
		return nil, fmt.Errorf("signalstore: waiter limit of %d exceeded for kind %q", maxStarlarkWaiters, kind)
	}
	signals := make([]*WorkflowSignal, 0, len(result.Signals))
	for _, signal := range result.Signals {
		signals = append(signals, workflowSignal(signal))
	}
	return signals, nil
}

func workflowSignal(signal internalsignalstore.Signal) *WorkflowSignal {
	return &WorkflowSignal{
		SignalName: signal.ID.String(),
		WorkflowID: signal.WorkflowID,
		RunID:      signal.RunID,
		Metadata:   signal.Metadata,
	}
}

func (m *Module) deliver(ctx workflow.Context, signal *WorkflowSignal) (bool, error) {
	if signal == nil || signal.SignalName == "" || signal.WorkflowID == "" || signal.RunID == "" {
		return false, fmt.Errorf("signalstore: valid signal is required")
	}
	if err := workflow.SignalExternalWorkflow(ctx, signal.WorkflowID, signal.RunID, signal.SignalName, nil).Get(ctx, nil); err != nil {
		var notFound *temporal.UnknownExternalWorkflowExecutionError
		if errors.As(err, &notFound) {
			return false, nil
		}
		return false, fmt.Errorf("signalstore: deliver waiter: %w", err)
	}
	return true, nil
}

func (m *Module) cleanup(ctx workflow.Context, signals []*WorkflowSignal) error {
	if len(signals) > maxStarlarkWaiters {
		return fmt.Errorf("signalstore: cleanup is limited to %d waiters", maxStarlarkWaiters)
	}
	if len(signals) == 0 {
		return nil
	}
	names := make([]string, 0, len(signals))
	for _, signal := range signals {
		if signal == nil || signal.SignalName == "" {
			return fmt.Errorf("signalstore: valid signals are required")
		}
		names = append(names, signal.SignalName)
	}
	if _, err := m.removeSignalsFn(ctx, RemoveSignalsArgs{SignalNames: names}).Get(ctx); err != nil {
		return fmt.Errorf("signalstore: cleanup waiters: %w", err)
	}
	return nil
}
