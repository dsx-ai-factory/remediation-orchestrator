// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"go.temporal.io/sdk/activity"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/ssaauth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	connectTimeout              = 8 * time.Second
	disconnectQuiesceMillis     = 250
	subscriptionRefreshInterval = 10 * time.Second
)

// Runtime carries per-build configuration and dependencies, not a broker client.
type Runtime struct {
	cfg    *ModuleConfig
	sc     signalstore.Client
	logger *slog.Logger

	machineStateEntrypoints machineStateEntrypointProvider
	executeWorkflow         executeWorkflowFunc
	tenantExecutor          *workflowexec.TenantExecutor
}

func newRuntime(cfg *ModuleConfig, sc signalstore.Client, logger *slog.Logger) *Runtime {
	return &Runtime{cfg: cfg, sc: sc, logger: logger}
}

// brokerDiagnosticURL removes credentials and URL parameters from log and error context.
func brokerDiagnosticURL(raw string) (string, error) {
	address := raw
	if strings.HasPrefix(address, ":") {
		address = "127.0.0.1" + address
	}
	if !strings.Contains(address, "://") {
		address = "tcp://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil || (parsed.Host == "" && parsed.Path == "") {
		return "", errors.New("invalid MQTT broker URL")
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String(), nil
}

func (r *Runtime) collect(ctx context.Context, previous collectorState) (collectorState, error) {
	var connected atomic.Pointer[topicRegistry]
	cfg, err := r.cfg.connectionConfig(ctx)
	if err != nil {
		return collectorState{}, err
	}
	tc := temporalutil.ClientFromContext(ctx)
	if tc == nil {
		return collectorState{}, fmt.Errorf("mqtt: no temporal client available in activity context")
	}
	if activity.HasHeartbeatDetails(ctx) {
		if restoreErr := activity.GetHeartbeatDetails(ctx, &previous); restoreErr != nil {
			return collectorState{}, fmt.Errorf("restore MQTT broker subscriptions: %w", restoreErr)
		}
	}
	brokerURL, err := brokerDiagnosticURL(cfg.BrokerURL)
	if err != nil {
		return collectorState{}, err
	}

	getCheckpointState := func() collectorState {
		if registry := connected.Load(); registry != nil {
			return collectorState{Topics: registry.brokerTopicsSnapshot()}
		}
		return previous
	}

	// Activity heartbeat that saves the checkpoint state.
	stopHeartbeat := make(chan struct{})
	var heartbeat sync.WaitGroup
	heartbeat.Go(func() {
		ticker := time.NewTicker(collectHeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				activity.RecordHeartbeat(ctx, getCheckpointState())
			case <-ctx.Done():
				return
			case <-stopHeartbeat:
				return
			}
		}
	})
	defer func() {
		close(stopHeartbeat)
		heartbeat.Wait()
		activity.RecordHeartbeat(ctx, getCheckpointState())
	}()

	// Registry setup.
	registry, err := newTopicRegistry(nil, tc, r.sc, r.logger)
	if err != nil {
		return collectorState{}, err
	}
	registry.taskQueue = activity.GetInfo(ctx).TaskQueue
	registry.executeWorkflow = r.executeWorkflow
	registry.tenantExecutor = r.tenantExecutor
	refreshSubscriptions := func() error {
		if refreshErr := registry.rebuildFromStore(ctx); refreshErr != nil {
			return refreshErr
		}
		return r.refreshMachineStateEntrypoints(ctx, registry)
	}
	// Load interests before connecting so a broker's queued QoS 1 messages can
	// be routed to their existing workflow channels on session resumption.
	if refreshErr := refreshSubscriptions(); refreshErr != nil {
		return collectorState{}, refreshErr
	}
	handler, reconnect, drainCallbacks := newCollectorCallbacks(ctx, registry)
	lost := make(chan error, 1)
	mqttClient, sessionPresent, err := connectBroker(&cfg, handler, lost, registry.logger)
	if err != nil {
		return collectorState{}, err
	}
	defer func() {
		drainCallbacks()
		mqttClient.Disconnect(disconnectQuiesceMillis)
	}()
	registry.setClient(mqttClient)
	err = registry.reconcileBrokerSession(ctx, previous.Topics, sessionPresent)
	connected.Store(registry)
	if err != nil {
		return collectorState{}, err
	}
	registry.logger.Info("connected to MQTT broker", "broker_url", brokerURL)

	// Start the subscription refresh loop.
	ticker := time.NewTicker(subscriptionRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return collectorState{}, ctx.Err()
		case err := <-lost:
			return collectorState{}, fmt.Errorf("mqtt connection lost: %w", err)
		case <-reconnect:
			if err := ctx.Err(); err != nil {
				return collectorState{}, err
			}
			return collectorState{}, fmt.Errorf("mqtt message not admitted; reconnecting for redelivery")
		case <-ticker.C:
			readCtx, cancel := context.WithTimeout(ctx, storeOperationTimeout)
			configChanged, readErr := tenant.ConfigRefChanged(readCtx)
			cancel()
			if readErr != nil {
				return collectorState{}, readErr
			}
			if configChanged {
				return getCheckpointState(), nil
			}
			if err := refreshSubscriptions(); err != nil {
				return collectorState{}, err
			}
			if err := registry.reconcileBrokerSession(ctx, nil, true); err != nil {
				return collectorState{}, err
			}
		}
	}
}

// newCollectorCallbacks keeps callback admission and reconnect decisions with
// the activity that owns the broker connection. Lookup, admission and
// machine-state starts are bounded. Context cancellation interrupts delivery;
// draining while the context is live waits for in-flight work before stopping
// callbacks.
func newCollectorCallbacks(ctx context.Context, registry *topicRegistry) (pahomqtt.MessageHandler, <-chan struct{}, func()) {
	var callbackMu sync.Mutex
	stopping := false
	failed := false
	reconnect := make(chan struct{}, 1)
	handler := func(_ pahomqtt.Client, msg pahomqtt.Message) {
		callbackMu.Lock()
		defer callbackMu.Unlock()
		if stopping || failed || ctx.Err() != nil {
			return
		}
		if registry.acceptMessage(ctx, msg.Topic(), msg.Payload()) {
			msg.Ack()
			return
		}
		failed = true
		if ctx.Err() == nil {
			select {
			case reconnect <- struct{}{}:
			default:
			}
		}
	}
	drain := func() {
		callbackMu.Lock()
		stopping = true
		callbackMu.Unlock()
	}
	return handler, reconnect, drain
}

func connectBroker(cfg *ModuleConfig, defaultHandler pahomqtt.MessageHandler, lost chan<- error, logger *slog.Logger) (pahomqtt.Client, bool, error) {
	brokerURL, err := brokerDiagnosticURL(cfg.BrokerURL)
	if err != nil {
		return nil, false, err
	}
	opts := pahomqtt.NewClientOptions().
		SetProtocolVersion(4).
		AddBroker(cfg.BrokerURL).
		SetClientID(cfg.MQTTClientID).
		SetAutoReconnect(false).
		SetAutoAckDisabled(true).
		SetCleanSession(false).
		SetConnectTimeout(connectTimeout).
		SetDefaultPublishHandler(defaultHandler).
		SetConnectionLostHandler(func(_ pahomqtt.Client, err error) {
			select {
			case lost <- err:
			default:
			}
		})

	if cfg.usesTLS() {
		tlsCfg, err := tlsConfigFromCAPath(cfg.RootCAPath)
		if err != nil {
			return nil, false, err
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
			return nil, false, fmt.Errorf("mqtt: %w", err)
		}
		warmCtx, cancel := context.WithTimeout(context.Background(), connectTimeout)
		if _, err := tokenSource.Token(warmCtx); err != nil {
			cancel()
			return nil, false, fmt.Errorf("mqtt: initial SSA token mint: %w", err)
		}
		cancel()
		opts.SetCredentialsProvider(func() (string, string) {
			ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
			defer cancel()
			token, err := tokenSource.Token(ctx)
			if err != nil {
				logger.Error("mqtt: failed to mint SSA OAuth2 token", "token_url", cfg.SSATokenURL, "error", err)
				return "oauthtoken", ""
			}
			return "oauthtoken", token
		})
	}

	mqttClient := pahomqtt.NewClient(opts)
	token := mqttClient.Connect()
	if !token.WaitTimeout(30 * time.Second) {
		logger.Warn("MQTT broker connection still pending; a worker restart may be needed",
			"broker_url", brokerURL, "elapsed", 30*time.Second)
		token.Wait()
	}
	if err := token.Error(); err != nil {
		return nil, false, fmt.Errorf("mqtt connect to %s: %w", brokerURL, err)
	}
	connectToken, ok := token.(*pahomqtt.ConnectToken)
	if !ok {
		mqttClient.Disconnect(disconnectQuiesceMillis)
		return nil, false, fmt.Errorf("mqtt connect to %s: missing broker session status", brokerURL)
	}
	return mqttClient, connectToken.SessionPresent(), nil
}
