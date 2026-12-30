// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"testing"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func readCorrelationLogs(t *testing.T, data []byte) []map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	var result []map[string]any
	for decoder.More() {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		result = append(result, record)
	}
	return result
}

func TestRegistryLogCorrelation(t *testing.T) {
	var output bytes.Buffer
	logger := slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(io.MultiWriter(w, &output), nil)
	}))
	ctx := temporalutil.WithClient(t.Context(), &mockTemporalClient{})
	var identities []string
	for i := range 2 {
		runtime := newRuntime(&ModuleConfig{BrokerURL: "tcp://broker.example:1883", MQTTClientID: "shared-client"}, &mockSignalstoreClient{}, logger)
		client := newMockMQTTClient()
		var onConnect pahomqtt.OnConnectHandler
		runtime.connectFunc = func(_ *ModuleConfig, callback pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, connectionLogger *slog.Logger) (pahomqtt.Client, error) {
			onConnect = callback
			connectionLogger.Info("connection diagnostic")
			return client, nil
		}
		start := output.Len()
		if err := runtime.ensureConnected(ctx); err != nil {
			t.Fatal(err)
		}
		for n := range 3 {
			if err := runtime.register(ctx, fmt.Sprintf("events/%d/%d", i, n), "workflow", "run", fmt.Sprintf("signal-%d", n)); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			onConnect(client)
		}
		var id string
		counts := map[string]int{}
		for _, record := range readCorrelationLogs(t, output.Bytes()[start:]) {
			identity, ok := record["registry"].(string)
			if !ok || uuid.Validate(identity) != nil {
				t.Fatalf("missing opaque registry identity: %v", record)
			}
			if id == "" {
				id = identity
			}
			if identity != id {
				t.Fatalf("one runtime changed registry from %q to %q", id, identity)
			}
			counts[record["msg"].(string)]++
		}
		if counts["rebuilt MQTT subscriptions from signalstore"] != 1 || counts["connected to MQTT broker"] != 1 {
			t.Fatalf("registrations/reconnects rebuilt the registry: %v", counts)
		}
		// Each reconnect validates and logs every topic under the same registry identity.
		if counts["subscribed to MQTT topic"] != 9 || counts["resubscribed all MQTT topics after reconnect"] != 3 || counts["connection diagnostic"] != 1 {
			t.Fatalf("missing subscription or reconnect control: %v", counts)
		}
		identities = append(identities, id)
	}
	if identities[0] == identities[1] {
		t.Fatal("independent registries with identical connection settings share an identity")
	}
	logger.Info("unrelated component")
	rows := readCorrelationLogs(t, output.Bytes())
	if _, ok := rows[len(rows)-1]["registry"]; ok {
		t.Fatal("registry attribute leaked onto the caller's logger")
	}
}

func TestFailedConnectionGetsDistinctRegistryIdentity(t *testing.T) {
	var output bytes.Buffer
	logger := slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(io.MultiWriter(w, &output), nil)
	}))
	runtime := newRuntime(&ModuleConfig{BrokerURL: "tcp://broker.example:1883"}, &mockSignalstoreClient{}, logger)
	ctx := temporalutil.WithClient(t.Context(), &mockTemporalClient{})
	attempts := 0
	runtime.connectFunc = func(*ModuleConfig, pahomqtt.OnConnectHandler, pahomqtt.MessageHandler, *slog.Logger) (pahomqtt.Client, error) {
		attempts++
		if attempts == 1 {
			return nil, fmt.Errorf("broker unavailable")
		}
		return newMockMQTTClient(), nil
	}
	if err := runtime.ensureConnected(ctx); err == nil {
		t.Fatal("failed broker attempt succeeded")
	}
	if err := runtime.ensureConnected(ctx); err != nil {
		t.Fatal(err)
	}
	var rebuilt []string
	var connected []string
	for _, row := range readCorrelationLogs(t, output.Bytes()) {
		id, ok := row["registry"].(string)
		if !ok || uuid.Validate(id) != nil {
			t.Fatalf("missing registry: %v", row)
		}
		switch row["msg"] {
		case "rebuilt MQTT subscriptions from signalstore":
			rebuilt = append(rebuilt, id)
		case "connected to MQTT broker":
			connected = append(connected, id)
		}
	}
	if len(rebuilt) != 2 || rebuilt[0] == rebuilt[1] || len(connected) != 1 || connected[0] != rebuilt[1] {
		t.Fatalf("failed and successful attempts were conflated: rebuilds=%v connects=%v", rebuilt, connected)
	}
}
