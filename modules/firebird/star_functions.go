// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func listBMsStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"List Firebird BMs in a project.",
		[]scriptrt.Param{{Name: "project", Doc: "Project name or ID. Uses default_project when empty.", Optional: true, Default: ""}},
		[]scriptrt.Return{{Name: "bms", Doc: "Firebird BMs in the project."}},
		func(ctx workflow.Context, project string) ([]*BM, error) {
			result, err := m.listBMsFn(ctx, projectArgs{Project: project}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.BMs, nil
		},
	)
}

func listTenantBMsStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"List every Firebird BM in the tenant.",
		nil,
		[]scriptrt.Return{{Name: "bms", Doc: "Every Firebird BM visible to the tenant."}},
		func(ctx workflow.Context) ([]*BM, error) {
			result, err := m.listTenantBMsFn(ctx, struct{}{}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.BMs, nil
		},
	)
}

func getBMStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"Get a Firebird BM by ID or name.",
		[]scriptrt.Param{
			{Name: "bm", Doc: "Firebird BM ID or project-local name."},
			{Name: "project", Doc: "Project name or ID. When empty, BM IDs resolve tenant-wide and BM names use default_project.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "bm", Doc: "The selected Firebird BM."}},
		func(ctx workflow.Context, bm, project string) (*BM, error) {
			result, err := m.getBMFn(ctx, getBMArgs{BM: bm, Project: project}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.BM, nil
		},
	)
}

func powerBMStarFn(m *module, action string) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"Change a Firebird BM power state.",
		[]scriptrt.Param{
			{Name: "bm", Doc: "Firebird BM ID or project-local name."},
			{Name: "project", Doc: "Project name or ID. When empty, BM IDs resolve tenant-wide and BM names use default_project.", Optional: true, Default: ""},
			{Name: "wait", Doc: "Wait for the asynchronous operation to finish.", Optional: true, Default: true},
			{Name: "timeout", Doc: "Optional operation wait timeout.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "operation", Doc: "The Firebird operation."}},
		func(ctx workflow.Context, bm, project string, wait bool, timeout string) (*Operation, error) {
			var (
				frozenTimeout string
				options       []temporalutil.ActivityOption
				err           error
			)
			if wait {
				frozenTimeout, options, err = m.operationWaitActivityParameters(ctx, timeout)
				if err != nil {
					return nil, err
				}
			}
			result, err := m.powerBMFn(ctx, powerBMArgs{BM: bm, Project: project, Action: action}).Get(ctx)
			if err != nil {
				return nil, err
			}
			if !wait {
				return result.Operation, nil
			}
			waited, err := m.waitOperationFn(
				ctx,
				waitOperationArgs{OperationID: result.Operation.ID, Timeout: frozenTimeout},
				options...,
			).Get(ctx)
			if err != nil {
				return nil, err
			}
			return waited.Operation, nil
		},
	)
}

func getOperationStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"Get a Firebird asynchronous operation.",
		[]scriptrt.Param{{Name: "operation_id", Doc: "Firebird operation ID."}},
		[]scriptrt.Return{{Name: "operation", Doc: "The Firebird operation."}},
		func(ctx workflow.Context, operationID string) (*Operation, error) {
			result, err := m.getOperationFn(ctx, operationArgs{OperationID: operationID}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.Operation, nil
		},
	)
}

func waitOperationStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"Wait for a Firebird asynchronous operation.",
		[]scriptrt.Param{
			{Name: "operation_id", Doc: "Firebird operation ID."},
			{Name: "timeout", Doc: "Optional wait timeout.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "operation", Doc: "The completed Firebird operation."}},
		func(ctx workflow.Context, operationID, timeout string) (*Operation, error) {
			frozenTimeout, options, err := m.operationWaitActivityParameters(ctx, timeout)
			if err != nil {
				return nil, err
			}
			result, err := m.waitOperationFn(
				ctx,
				waitOperationArgs{OperationID: operationID, Timeout: frozenTimeout},
				options...,
			).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.Operation, nil
		},
	)
}

func listMaintenanceEventsStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"List tenant Firebird maintenance events.",
		[]scriptrt.Param{
			{Name: "status", Doc: "Event status: all, active, cleared, requested, or open.", Optional: true, Default: "all"},
			{Name: "bm", Doc: "Optional BM ID or name.", Optional: true, Default: ""},
			{Name: "project", Doc: "Project name or ID. When empty, BM IDs resolve tenant-wide and BM names use default_project.", Optional: true, Default: ""},
			{Name: "updated_since", Doc: "Optional RFC3339 timestamp.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "events", Doc: "Matching Firebird maintenance events."}},
		func(ctx workflow.Context, status, bm, project, updatedSince string) ([]*MaintenanceEvent, error) {
			result, err := m.listMaintenanceEventsFn(ctx, listMaintenanceEventsArgs{
				Status: status, BM: bm, Project: project, UpdatedSince: updatedSince,
			}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.Events, nil
		},
	)
}

func getMaintenanceEventStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"Get a Firebird maintenance event.",
		[]scriptrt.Param{{Name: "event_id", Doc: "Firebird maintenance event ID."}},
		[]scriptrt.Return{{Name: "event", Doc: "The maintenance event."}},
		func(ctx workflow.Context, eventID string) (*MaintenanceEvent, error) {
			result, err := m.getMaintenanceEventFn(ctx, maintenanceEventArgs{EventID: eventID}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.Event, nil
		},
	)
}

func ackMaintenanceEventStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"Acknowledge a Firebird maintenance event.",
		[]scriptrt.Param{{Name: "event_id", Doc: "Firebird maintenance event ID."}},
		[]scriptrt.Return{{Name: "event", Doc: "The acknowledged maintenance event."}},
		func(ctx workflow.Context, eventID string) (*MaintenanceEvent, error) {
			result, err := m.ackMaintenanceEventFn(ctx, maintenanceEventArgs{EventID: eventID}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.Event, nil
		},
	)
}

func createMaintenanceEventStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"Create a tenant Firebird maintenance event for a BM.",
		[]scriptrt.Param{
			{Name: "bm", Doc: "Firebird BM ID or project-local name."},
			{Name: "severity", Doc: "Severity: S0_CRITICAL, S1_HIGH, S2_MEDIUM, or S3_LOW."},
			{Name: "code", Doc: "Event code identifier."},
			{Name: "project", Doc: "Project name or ID. When empty, BM IDs resolve tenant-wide and BM names use default_project.", Optional: true, Default: ""},
			{Name: "comment", Doc: "Optional event comment.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "event", Doc: "The created maintenance event."}},
		func(ctx workflow.Context, bm, severity, code, project, comment string) (*MaintenanceEvent, error) {
			result, err := m.createMaintenanceEventFn(ctx, createMaintenanceEventArgs{
				BM: bm, Project: project, Severity: severity, Code: code, Comment: comment,
			}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.Event, nil
		},
	)
}

func ackMaintenanceEventsForBMStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"Acknowledge all active Firebird maintenance events for a BM.",
		[]scriptrt.Param{
			{Name: "bm", Doc: "Firebird BM ID or project-local name."},
			{Name: "project", Doc: "Project name or ID. When empty, BM IDs resolve tenant-wide and BM names use default_project.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "event", Doc: "The resulting maintenance event."}},
		func(ctx workflow.Context, bm, project string) (*MaintenanceEvent, error) {
			result, err := m.ackMaintenanceEventsForBMFn(ctx, getBMArgs{BM: bm, Project: project}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.Event, nil
		},
	)
}

func waitForMaintenanceEventStarFn(m *module) scriptrt.StarFn {
	return scriptrt.MakeStarFn(
		"Wait for an open Firebird maintenance event (ACTIVE or REQUESTED) for a BM.",
		[]scriptrt.Param{
			{Name: "bm", Doc: "Firebird BM ID or project-local name."},
			{Name: "project", Doc: "Project name or ID. When empty, BM IDs resolve tenant-wide and BM names use default_project.", Optional: true, Default: ""},
			{Name: "timeout", Doc: "Maximum time to wait.", Optional: true, Default: "1h"},
		},
		[]scriptrt.Return{{Name: "event", Doc: "The open maintenance event."}},
		func(ctx workflow.Context, bm, project, timeout string) (*MaintenanceEvent, error) {
			duration, err := positiveDuration("timeout", timeout)
			if err != nil {
				return nil, err
			}
			resolved, err := m.getBMFn(ctx, getBMArgs{BM: bm, Project: project}).Get(ctx)
			if err != nil {
				return nil, err
			}
			signal, err := m.createMaintenanceSignalFn(ctx, signalstore.CreatePollerSignalArgs{
				Metadata: map[string]any{"bm_id": resolved.BM.ID},
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("register Firebird maintenance-event wait: %w", err)
			}

			var event MaintenanceEvent
			ok, _ := workflow.GetSignalChannel(ctx, signal.SignalName).ReceiveWithTimeout(ctx, duration, &event)
			_, removeErr := m.removeMaintenanceSignalFn(ctx, signalstore.RemoveSignalArgs{SignalName: signal.SignalName}).Get(ctx)
			if removeErr != nil {
				return nil, fmt.Errorf("remove Firebird maintenance-event wait: %w", removeErr)
			}
			if !ok {
				return nil, fmt.Errorf("timed out after %s waiting for a Firebird maintenance event for BM %q", duration, bm)
			}
			return &event, nil
		},
	)
}

func (m *module) operationWaitActivityParameters(ctx workflow.Context, raw string) (string, []temporalutil.ActivityOption, error) {
	var (
		timeout time.Duration
		err     error
	)
	if raw == "" {
		timeout, err = m.config.operationWaitTimeoutForWorkflow(ctx)
	} else {
		timeout, err = positiveDuration("timeout", raw)
	}
	if err != nil {
		return "", nil, err
	}
	activityTimeout := timeout + time.Minute
	return timeout.String(), []temporalutil.ActivityOption{
		temporalutil.WithActivityStartToCloseTimeout(activityTimeout),
		func(options *workflow.ActivityOptions) {
			options.ScheduleToCloseTimeout = activityTimeout
		},
	}, nil
}
