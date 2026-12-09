// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	forwarderWorkflowName = "mqtt/forward"
	forwarderUpdateName   = "mqtt/message"
	// Cap the JSON-encoded checkpoint and each accepted envelope at 512 KiB,
	// leaving margin beneath Temporal's 2 MiB payload limit for converter metadata.
	maxForwardingCheckpointBytes = 512 * 1024
	// Keep these history guards even if a namespace raises or disables its
	// Continue-As-New suggestion; each recipient signal adds history.
	forwarderHistoryBytes  = 4 * 1024 * 1024
	forwarderHistoryEvents = 4096
)

// forwardingMessage fixes the recipient runs at broker capture time. Signalstore
// only discovers recipients; it does not own messages accepted by this workflow.
type forwardingMessage struct {
	Topic      string
	Payload    string
	Recipients []forwardingRecipient
}

type forwardingRecipient struct {
	WorkflowID string
	RunID      string
	SignalName string
}

// forwardingCheckpointSize uses the same encoded array for collector prechecks
// and workflow admission, including the single-message array overhead.
func forwardingCheckpointSize(pending []forwardingMessage, message forwardingMessage) (int, error) {
	checkpoint := make([]forwardingMessage, 0, len(pending)+1)
	checkpoint = append(checkpoint, pending...)
	checkpoint = append(checkpoint, message)
	encoded, err := json.Marshal(checkpoint)
	return len(encoded), err
}

// WithTenantWorkflowExecutor scopes forwarding workflows to their tenant.
func WithTenantWorkflowExecutor(executor *workflowexec.TenantExecutor) Option {
	return func(m *Module) { m.runtime.tenantExecutor = executor }
}

func (r *topicRegistry) acceptForwarding(ctx context.Context, message forwardingMessage) error {
	if r.tenantExecutor == nil {
		return fmt.Errorf("mqtt forwarding requires a tenant workflow executor")
	}
	return r.tenantExecutor.UpdateWithStart(ctx, r.tc, workflowexec.TenantStartRequest{
		ID:      workflowexec.LogicalID("mqtt-forward"),
		Options: client.StartWorkflowOptions{TaskQueue: r.taskQueue},
	}, forwarderUpdateName, message, forwarderWorkflowName, []forwardingMessage(nil))
}

// RegisterForwarder registers the workflow on the process worker, independently
// of the currently configured tenant modules. Existing accepted work can finish
// after MQTT collection is removed from a tenant configuration.
func RegisterForwarder(w worker.Worker) {
	w.RegisterWorkflow(forwarderWorkflowName, ForwardWorkflow)
}

// ForwardWorkflow signals captured runs in admission order. Pending messages
// contain only unfinished recipients, so rollover cannot reissue a completed
// signal command. Temporal owns retries before each signal future resolves.
func ForwardWorkflow(ctx workflow.Context, pending []forwardingMessage) error {
	err := workflow.SetUpdateHandlerWithOptions(ctx, forwarderUpdateName,
		func(_ workflow.Context, message forwardingMessage) error {
			pending = append(pending, message)
			return nil
		},
		workflow.UpdateHandlerOptions{Validator: func(message forwardingMessage) error {
			size, err := forwardingCheckpointSize(pending, message)
			if err != nil {
				return err
			}
			if size > maxForwardingCheckpointBytes {
				return fmt.Errorf("MQTT forwarding checkpoint exceeds %d bytes", maxForwardingCheckpointBytes)
			}
			return nil
		}})
	if err != nil {
		return err
	}
	for {
		if shouldRolloverForwarder(ctx) {
			if err := workflow.Await(ctx, func() bool { return workflow.AllHandlersFinished(ctx) }); err != nil {
				return err
			}
			return workflow.NewContinueAsNewError(ctx, forwarderWorkflowName, pending)
		}
		if len(pending) == 0 {
			if err := workflow.Await(ctx, func() bool { return len(pending) != 0 }); err != nil {
				return err
			}
			continue
		}
		message := pending[0]
		if len(message.Recipients) == 0 {
			pending[0] = forwardingMessage{}
			pending = pending[1:]
			continue
		}
		recipient := message.Recipients[0]
		err := workflow.SignalExternalWorkflow(ctx, recipient.WorkflowID, recipient.RunID, recipient.SignalName, message.Payload).Get(ctx, nil)
		if err == nil {
			workflow.GetLogger(ctx).Info("MQTT signal delivered", "topic", message.Topic, "payload_bytes", len(message.Payload), "workflow_id", recipient.WorkflowID, "run_id", recipient.RunID, "signal_name", recipient.SignalName)
		} else {
			var missing *temporal.UnknownExternalWorkflowExecutionError
			if errors.As(err, &missing) {
				workflow.GetLogger(ctx).Warn("MQTT subscriber workflow not found; delivery skipped", "topic", message.Topic, "payload_bytes", len(message.Payload), "workflow_id", recipient.WorkflowID, "run_id", recipient.RunID, "signal_name", recipient.SignalName, "error", err)
			} else {
				workflow.GetLogger(ctx).Warn("MQTT subscriber signal rejected", "topic", message.Topic, "payload_bytes", len(message.Payload), "workflow_id", recipient.WorkflowID, "run_id", recipient.RunID, "signal_name", recipient.SignalName, "error", err)
			}
		}
		pending[0].Recipients = pending[0].Recipients[1:]
		if len(pending[0].Recipients) == 0 {
			pending[0] = forwardingMessage{}
			pending = pending[1:]
		}
	}
}

func shouldRolloverForwarder(ctx workflow.Context) bool {
	info := workflow.GetInfo(ctx)
	return info.GetContinueAsNewSuggested() || info.GetCurrentHistoryLength() >= forwarderHistoryEvents || info.GetCurrentHistorySize() >= forwarderHistoryBytes
}
