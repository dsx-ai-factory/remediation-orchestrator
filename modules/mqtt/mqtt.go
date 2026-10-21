// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mqtt

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	signalstoremod "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/ssaauth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

const (
	ensureConnectedScheduleID   = "schedule_mqtt_ensure_connected"
	ensureConnectedWorkflowName = "ensure_connected"

	connectTimeout = 8 * time.Second
)

var _ core.ScheduleProvider = (*Module)(nil)

// Module exposes MQTT event sources to Starlark workflows.
type Module struct {
	consumerHealthChecks metric.Int64Counter
	cfg                  *ModuleConfig
	sc                   signalstore.Client
	logger               *slog.Logger

	machineStateEntrypoints machineStateEntrypointProvider
	taskQueue               string
	executeWorkflow         executeWorkflowFunc

	mu          sync.Mutex
	registry    *topicRegistry
	connectFunc func(cfg *ModuleConfig, onConnect pahomqtt.OnConnectHandler, defaultHandler pahomqtt.MessageHandler, logger *slog.Logger) (pahomqtt.Client, error)

	registerFn           temporalutil.ExecuteActivityFunc[registerArgs, registerResult]
	deregisterWorkflowFn temporalutil.ExecuteActivityFunc[deregisterWorkflowArgs, deregisterWorkflowResult]
	ensureConnectedFn    temporalutil.ExecuteActivityFunc[ensureConnectedArgs, ensureConnectedResult]
}

// NewModule creates the MQTT module without opening a broker connection.
func NewModule(cfg *ModuleConfig, w worker.Worker, ss *signalstoremod.Module, logger *slog.Logger, opts ...Option) (*Module, error) {
	if ss == nil {
		return nil, fmt.Errorf("mqtt module requires the signalstore module")
	}
	healthChecks, err := otel.GetMeterProvider().Meter("maestro-mqtt").Int64Counter(
		"maestro_mqtt_consumer_health_checks_total", metric.WithDescription("MQTT maintenance activity attempts by observed connection or refresh outcome"),
	)
	if err != nil {
		return nil, fmt.Errorf("create MQTT consumer health counter: %w", err)
	}
	m := &Module{
		consumerHealthChecks: healthChecks,
		cfg:                  cfg,
		sc:                   ss.Client,
		logger:               logger,
	}
	for _, opt := range opts {
		opt(m)
	}
	m.registerActivities(w)
	w.RegisterWorkflow(ensureConnectedWorkflowName, m.ensureConnectedWorkflow)
	return m, nil
}

func (m *Module) ensureConnectedWorkflow(ctx workflow.Context) error {
	_, err := m.ensureConnectedFn(ctx, ensureConnectedArgs{}).Get(ctx)
	return err
}

// CleanupWorkflow removes in-memory subscriptions for a completed workflow.
func (m *Module) CleanupWorkflow(ctx workflow.Context) error {
	if ctx == nil {
		return nil
	}
	info := workflow.GetInfo(ctx)
	_, err := m.deregisterWorkflowFn(ctx, deregisterWorkflowArgs{
		WorkflowID: info.WorkflowExecution.ID,
		RunID:      info.WorkflowExecution.RunID,
	}).Get(ctx)
	return err
}

// ScheduleSpecs keeps the lazy MQTT connection warm after module load.
func (m *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	return []client.ScheduleOptions{{
		ID: ensureConnectedScheduleID,
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: 10 * time.Second}},
		},
		Action: &client.ScheduleWorkflowAction{
			ID:        ensureConnectedScheduleID,
			Workflow:  ensureConnectedWorkflowName,
			TaskQueue: taskQueue,
		},
	}}
}

func (m *Module) ensureConnected(ctx context.Context) error {
	registry, err := m.ensureRegistry(ctx)
	if err != nil {
		return err
	}
	if err := m.refreshMachineStateEntrypoints(ctx, registry); err != nil {
		return fmt.Errorf("mqtt: refresh machine-state entrypoints: %w", err)
	}
	return nil
}

func (m *Module) ensureRegistry(ctx context.Context) (*topicRegistry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.registry != nil {
		return m.registry, nil
	}

	tc := temporalutil.ClientFromContext(ctx)
	if tc == nil {
		return nil, fmt.Errorf("mqtt: no temporal client available in context")
	}

	registry, err := newTopicRegistry(nil, tc, m.sc, m.logger)
	if err != nil {
		return nil, fmt.Errorf("mqtt: create topic registry: %w", err)
	}
	m.registry = registry
	m.registry.configureMachineStateStarter(m.taskQueue, m.executeWorkflow)
	if rebuildErr := m.registry.rebuildFromStore(ctx); rebuildErr != nil {
		m.registry = nil
		return nil, fmt.Errorf("mqtt: rebuild subscriptions from signalstore: %w", rebuildErr)
	}

	onConnect := func(_ pahomqtt.Client) {
		m.registry.resubscribeAll()
	}
	defaultHandler := func(c pahomqtt.Client, msg pahomqtt.Message) {
		m.registry.messageHandler(c, msg)
	}

	connect := m.connectFunc
	if connect == nil {
		connect = defaultConnect
	}
	mqttClient, err := connect(m.cfg, onConnect, defaultHandler, m.logger)
	if err != nil {
		m.registry = nil
		return nil, err
	}

	m.logger.Info("connected to MQTT broker", "broker_url", m.cfg.BrokerURL)

	m.registry.setClient(mqttClient)
	m.registry.resubscribeAll()
	return m.registry, nil
}

func defaultConnect(cfg *ModuleConfig, onConnect pahomqtt.OnConnectHandler, defaultHandler pahomqtt.MessageHandler, logger *slog.Logger) (pahomqtt.Client, error) {
	clientID := cfg.MQTTClientID
	if clientID == "" {
		clientID = "maestro-mqtt"
	}

	opts := pahomqtt.NewClientOptions().
		SetProtocolVersion(4).
		AddBroker(cfg.BrokerURL).
		SetClientID(clientID).
		SetAutoReconnect(true).
		SetAutoAckDisabled(true).
		SetCleanSession(false).
		SetOnConnectHandler(onConnect).
		SetConnectTimeout(connectTimeout).
		SetDefaultPublishHandler(defaultHandler)

	if cfg.usesTLS() {
		tlsCfg, err := tlsConfigFromCAPath(cfg.RootCAPath)
		if err != nil {
			return nil, err
		}
		opts.SetTLSConfig(tlsCfg)
	}

	if cfg.usesOAuth2() {
		tokenSource, err := ssaauth.NewTokenSource(ssaauth.Config{
			TokenURL:         cfg.SSATokenURL,
			ClientID:         cfg.ClientID,
			ClientSecretPath: cfg.ClientSecretPath,
			Scope:            cfg.scope(),
		})
		if err != nil {
			return nil, fmt.Errorf("mqtt: %w", err)
		}
		warmCtx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		if _, err := tokenSource.Token(warmCtx); err != nil {
			cancel()
			return nil, fmt.Errorf("mqtt: initial SSA token mint: %w", err)
		}
		cancel()
		opts.SetCredentialsProvider(func() (string, string) {
			ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
			defer cancel()
			token, err := tokenSource.Token(ctx)
			if err != nil {
				logger.Error("mqtt: failed to mint SSA OAuth2 token",
					"token_url", cfg.SSATokenURL, "error", err)
				return "oauthtoken", ""
			}
			return "oauthtoken", token
		})
	}

	mqttClient := pahomqtt.NewClient(opts)
	if token := mqttClient.Connect(); token.Wait() && token.Error() != nil {
		return nil, fmt.Errorf("mqtt connect to %s: %w", cfg.BrokerURL, token.Error())
	}
	return mqttClient, nil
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
				return &OnTopicEventSource{
					topic:      topic,
					registerFn: m.registerFn,
				}, nil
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
