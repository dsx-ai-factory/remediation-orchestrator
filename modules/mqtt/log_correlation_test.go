// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/otel"
	"go.temporal.io/sdk/testsuite"
	sdkworker "go.temporal.io/sdk/worker"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func readCorrelationLogs(t *testing.T, data []byte) []map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	var result []map[string]any
	for {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil {
			if err == io.EOF {
				return result
			}
			t.Fatal(err)
		}
		result = append(result, record)
	}
}

func TestCollectorRegistryLogCorrelation(t *testing.T) {
	address := startCollectorBroker(t)
	var output bytes.Buffer
	logger := slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(io.MultiWriter(w, &output), &slog.HandlerOptions{Level: slog.LevelDebug})
	}))
	counter, err := otel.GetMeterProvider().Meter("mqtt-registry-test").Int64Counter("mqtt_registry_test_completions")
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenant.WithConfigRefChangeProbe(temporalutil.WithClient(context.Background(), &mockTemporalClient{}), func(context.Context) (bool, error) {
		return true, nil
	})
	attempts := []struct {
		name    string
		url     string
		connect bool
	}{
		{name: "failed connection", url: "tcp://127.0.0.1:1"},
		{name: "first activity", url: address, connect: true},
		{name: "next activity", url: address, connect: true},
	}
	var identities []string
	for _, attempt := range attempts {
		t.Run(attempt.name, func(t *testing.T) {
			module := &Module{runtime: newRuntime(&ModuleConfig{BrokerURL: attempt.url}, &mockSignalstoreClient{}, logger), consumerHealthChecks: counter}
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			env.SetTestTimeout(subscriptionRefreshInterval + connectTimeout + 5*time.Second)
			env.SetWorkerOptions(sdkworker.Options{BackgroundActivityContext: ctx})
			env.RegisterActivity(module.collectActivity)
			start := output.Len()
			_, err := env.ExecuteActivity(module.collectActivity, collectorState{})
			if (err == nil) != attempt.connect {
				t.Fatalf("collector activity error = %v, want connection success %v", err, attempt.connect)
			}
			counts := make(map[string]int)
			var identity string
			for _, row := range readCorrelationLogs(t, output.Bytes()[start:]) {
				id, ok := row["registry"].(string)
				if !ok || uuid.Validate(id) != nil {
					t.Fatalf("missing opaque registry identity: %v", row)
				}
				if identity == "" {
					identity = id
				} else if id != identity {
					t.Fatalf("one activity changed registry identity from %q to %q", identity, id)
				}
				counts[row["msg"].(string)]++
			}
			wantConnected := 0
			if attempt.connect {
				wantConnected = 1
			}
			if counts["rebuilt MQTT subscriptions from signalstore"] != 1 || counts["connected to MQTT broker"] != wantConnected {
				t.Fatalf("collector registry log sequence = %v", counts)
			}
			for _, previous := range identities {
				if identity == previous {
					t.Fatal("separate activity attempts shared a registry identity")
				}
			}
			identities = append(identities, identity)
		})
	}
	logger.Info("unrelated component")
	rows := readCorrelationLogs(t, output.Bytes())
	if _, ok := rows[len(rows)-1]["registry"]; ok {
		t.Fatal("registry identity leaked to caller logger")
	}
}
