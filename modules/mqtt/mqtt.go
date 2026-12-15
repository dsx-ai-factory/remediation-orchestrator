// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	signalstoremod "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	// Keep the schedule ID so an existing tenant schedule is updated in place.
	collectScheduleID           = "schedule_mqtt_ensure_connected"
	collectActivityName         = "mqtt/collect"
	collectWorkflowName         = collectActivityName
	collectLauncherWorkflowName = "mqtt/launch-collector"
	collectOwnerID              = "mqtt-collector"
	legacyWorkflowName          = "ensure_connected"
	cleanupVersion              = "mqtt-collector-cleanup"
)

var _ core.ScheduleProvider = (*Module)(nil)

// Module exposes MQTT event sources to Starlark workflows. Only collect activities
// own broker sockets; rebuilding a module cannot take over a live session.
type Module struct {
	runtime              *Runtime
	consumerHealthChecks metric.Int64Counter
	collectFn            temporalutil.ExecuteActivityFunc[collectorState, collectorState]
	deregisterWorkflowFn temporalutil.ExecuteActivityFunc[deregisterWorkflowArgs, deregisterWorkflowResult]
	ensureConnectedFn    temporalutil.ExecuteActivityFunc[ensureConnectedArgs, ensureConnectedResult]
}

// NewModule constructs workflow bindings and activities without connecting to the broker.
func NewModule(cfg *ModuleConfig, w worker.Worker, ss *signalstoremod.Module, logger *slog.Logger, opts ...Option) (*Module, error) {
	if ss == nil {
		return nil, fmt.Errorf("mqtt module requires the signalstore module")
	}
	healthChecks, err := otel.GetMeterProvider().Meter("maestro-mqtt").Int64Counter(
		"maestro_mqtt_consumer_health_checks_total",
		metric.WithDescription("MQTT collector activity completions grouped by outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create MQTT consumer health counter: %w", err)
	}
	m := &Module{runtime: newRuntime(cfg, ss.Client, logger), consumerHealthChecks: healthChecks}
	for _, opt := range opts {
		opt(m)
	}
	m.registerActivities(w)
	w.RegisterWorkflow(collectWorkflowName, m.collectWorkflow)
	w.RegisterWorkflow(collectLauncherWorkflowName, m.collectLauncherWorkflow)
	w.RegisterWorkflow(legacyWorkflowName, m.ensureConnectedWorkflow)
	return m, nil
}

// Retain the former schedule workflow so an in-flight run can replay and
// terminate; new schedule runs use the collector launcher.
func (m *Module) ensureConnectedWorkflow(ctx workflow.Context) error {
	_, err := m.ensureConnectedFn(ctx, ensureConnectedArgs{}).Get(ctx)
	return err
}

// CleanupWorkflow preserves recorded deregistration commands during replay.
// Older executions can call it twice; the registered activity is a no-op.
func (m *Module) CleanupWorkflow(ctx workflow.Context) error {
	if ctx == nil || workflow.GetVersion(ctx, cleanupVersion, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		return nil
	}
	info := workflow.GetInfo(ctx)
	_, err := m.deregisterWorkflowFn(ctx, deregisterWorkflowArgs{
		WorkflowID: info.WorkflowExecution.ID,
		RunID:      info.WorkflowExecution.RunID,
	}).Get(ctx)
	return err
}

func (m *Module) collectWorkflow(ctx workflow.Context, previous collectorState) (*collectorState, error) {
	current, err := m.collectFn(ctx, previous).Get(ctx)
	if err != nil {
		return nil, err
	}
	// The next activity loads the changed tenant configuration. Carry known
	// filters so it can remove obsolete ones from a resumed broker session.
	return nil, workflow.NewContinueAsNewError(ctx, collectWorkflowName, *current)
}

// Each schedule run starts the same tenant-owned child. Waiting on the child
// keeps the schedule's SKIP overlap policy effective while the collector runs.
func (m *Module) collectLauncherWorkflow(ctx workflow.Context) error {
	if m.runtime.tenantExecutor == nil {
		return fmt.Errorf("mqtt collector requires a tenant workflow executor")
	}
	child, err := m.runtime.tenantExecutor.ExecuteChild(ctx, workflowexec.TenantChildRequest{
		ID: workflowexec.LogicalID(collectOwnerID),
		Options: workflow.ChildWorkflowOptions{
			ParentClosePolicy: enums.PARENT_CLOSE_POLICY_TERMINATE,
		},
	}, collectWorkflowName, collectorState{})
	if err != nil {
		return err
	}
	if err := child.Get(ctx, nil); err != nil {
		var already *temporal.ChildWorkflowExecutionAlreadyStartedError
		if errors.As(err, &already) {
			// A recreated schedule must not cancel or take over the live owner.
			return nil
		}
		return err
	}
	return nil
}

// ScheduleSpecs starts a tenant-scoped launcher on the tenant task queue.
func (m *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	return []client.ScheduleOptions{{
		ID:      collectScheduleID,
		Overlap: enums.SCHEDULE_OVERLAP_POLICY_SKIP,
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: 10 * time.Second}},
		},
		Action: &client.ScheduleWorkflowAction{
			ID:        collectScheduleID,
			Workflow:  collectLauncherWorkflowName,
			TaskQueue: taskQueue,
		},
	}}
}

func (m *Module) Doc() string {
	return `Provides MQTT event sources for use with patterns.select().
Use mqtt.on_topic(topic) to create an event source that fires when a message
arrives on the given MQTT topic.
Use mqtt.on_machine_state(callback_name, workflow) to start a workflow for each
validated machine-state incident.`
}

func (m *Module) ToStarDict(s *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
	dict := scriptrt.StarDict{
		"on_topic": scriptrt.MakeStarFn(
			"Create an event source that fires when an MQTT message arrives on the given topic. Use as a key in patterns.select().",
			[]scriptrt.Param{
				{Name: "topic", Doc: "The MQTT topic to subscribe to."},
			},
			[]scriptrt.Return{
				{Name: "event_source", Doc: "An event source for use with patterns.select()."},
			},
			func(_ workflow.Context, topic string) (*OnTopicEventSource, error) {
				return &OnTopicEventSource{topic: topic}, nil
			},
		),
	}
	dict["on_machine_state"] = m.onMachineStateStarFn(s)
	return dict
}

func (m *Module) StarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("An event source that fires when an MQTT message arrives. Created by mqtt.on_topic().", &OnTopicEventSource{}),
	}
}
