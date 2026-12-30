// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/ssaauth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

const connectTimeout = 8 * time.Second

// Runtime holds the MQTT connection and subscriptions used by a module.
// Creating it does not connect to the broker; the first activity that needs MQTT
// opens the connection.
type Runtime struct {
	cfg    *ModuleConfig
	sc     signalstore.Client
	logger *slog.Logger

	machineStateEntrypoints machineStateEntrypointProvider
	taskQueue               string
	executeWorkflow         executeWorkflowFunc

	mu          sync.Mutex
	closed      bool
	closeDone   chan struct{}
	registry    *topicRegistry
	connectFunc func(cfg *ModuleConfig, onConnect pahomqtt.OnConnectHandler, defaultHandler pahomqtt.MessageHandler, logger *slog.Logger) (pahomqtt.Client, error)
}

func newRuntime(cfg *ModuleConfig, sc signalstore.Client, logger *slog.Logger) *Runtime {
	return &Runtime{cfg: cfg, sc: sc, logger: logger}
}

func (r *Runtime) register(ctx context.Context, topic, workflowID, runID, signalName string) error {
	if err := r.ensureConnected(ctx); err != nil {
		return err
	}
	return r.registry.register(topic, workflowID, runID, signalName)
}

func (r *Runtime) deregisterWorkflow(workflowID, runID string) {
	registry := r.initializedRegistry()
	if registry != nil {
		registry.deregisterWorkflow(workflowID, runID)
	}
}

func (r *Runtime) initializedRegistry() *topicRegistry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.registry
}

func (r *Runtime) ensureConnected(ctx context.Context) error {
	registry, err := r.ensureRegistry(ctx)
	if err != nil {
		return err
	}
	if err := r.refreshMachineStateEntrypoints(ctx, registry); err != nil {
		return fmt.Errorf("mqtt: refresh machine-state entrypoints: %w", err)
	}
	return nil
}

func (r *Runtime) ensureRegistry(ctx context.Context) (*topicRegistry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, fmt.Errorf("mqtt runtime is closed")
	}

	if r.registry != nil {
		return r.registry, nil
	}

	cfg, err := r.cfg.connectionConfig(ctx)
	if err != nil {
		return nil, err
	}

	tc := temporalutil.ClientFromContext(ctx)
	if tc == nil {
		return nil, fmt.Errorf("mqtt: no temporal client available in context")
	}

	registry, err := newTopicRegistry(nil, tc, r.sc, r.logger)
	if err != nil {
		return nil, fmt.Errorf("mqtt: create topic registry: %w", err)
	}
	r.registry = registry
	r.registry.configureMachineStateStarter(r.taskQueue, r.executeWorkflow)
	if rebuildErr := r.registry.rebuildFromStore(ctx); rebuildErr != nil {
		r.registry = nil
		return nil, fmt.Errorf("mqtt: rebuild subscriptions from signalstore: %w", rebuildErr)
	}

	onConnect := func(c pahomqtt.Client) {
		if !registry.beginCallback() {
			return
		}
		defer registry.callbacks.Done()
		registry.setClient(c)
		registry.resubscribeAll()
	}
	defaultHandler := func(c pahomqtt.Client, msg pahomqtt.Message) {
		registry.messageHandler(c, msg)
	}

	connect := r.connectFunc
	if connect == nil {
		connect = func(cfg *ModuleConfig, connected pahomqtt.OnConnectHandler, handler pahomqtt.MessageHandler, logger *slog.Logger) (pahomqtt.Client, error) {
			return defaultConnect(cfg, connected, handler, logger, registry.beginConnection)
		}
	}
	mqttClient, err := connect(&cfg, onConnect, defaultHandler, registry.logger)
	if err != nil {
		r.registry = nil
		return nil, err
	}

	registry.logger.Info("connected to MQTT broker", "broker_url", r.cfg.BrokerURL)

	registry.setClient(mqttClient)
	registry.subscribePending()
	return r.registry, nil
}

func defaultConnect(cfg *ModuleConfig, onConnect pahomqtt.OnConnectHandler, defaultHandler pahomqtt.MessageHandler, logger *slog.Logger, beforeConnect func()) (pahomqtt.Client, error) {
	opts := pahomqtt.NewClientOptions().
		SetProtocolVersion(4).
		AddBroker(cfg.BrokerURL).
		SetClientID(cfg.MQTTClientID).
		SetAutoReconnect(true).
		SetAutoAckDisabled(true).
		SetCleanSession(false).
		SetOnConnectHandler(onConnect).
		SetConnectTimeout(connectTimeout).
		SetDefaultPublishHandler(defaultHandler).
		SetConnectionAttemptHandler(func(_ *url.URL, cfg *tls.Config) *tls.Config {
			beforeConnect()
			return cfg
		})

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
