// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.temporal.io/sdk/testsuite"
	sdkworker "go.temporal.io/sdk/worker"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestConsumerHealthReportsCollectionOutcomes(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	counter, err := provider.Meter("test-mqtt").Int64Counter("maestro_mqtt_consumer_health_checks_total")
	if err != nil {
		t.Fatal(err)
	}
	m := &Module{runtime: newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, nil, slogt.New(t)), consumerHealthChecks: counter}
	_, err = m.collectActivity(t.Context(), collectorState{})
	if err == nil {
		t.Fatal("collector should fail without a Temporal client")
	}

	brokerURL := startCollectorBroker(t)
	m.runtime = newRuntime(&ModuleConfig{BrokerURL: brokerURL}, &mockSignalstoreClient{}, slogt.New(t))
	ctx := temporalutil.WithClient(t.Context(), &mockTemporalClient{})
	ctx = tenant.WithConfigRefChangeProbe(ctx, func(context.Context) (bool, error) { return true, nil })
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.SetTestTimeout(subscriptionRefreshInterval + 5*time.Second)
	env.SetWorkerOptions(sdkworker.Options{BackgroundActivityContext: ctx})
	env.RegisterActivity(m.collectActivity)
	result, err := env.ExecuteActivity(m.collectActivity, collectorState{})
	if err != nil {
		t.Fatalf("collector config-change return: %v", err)
	}
	var state collectorState
	if err := result.Get(&state); err != nil {
		t.Fatal(err)
	}
	if state.BrokerURL != brokerURL || state.ClientID != "maestro-mqtt" {
		t.Fatalf("config-change checkpoint = %+v", state)
	}

	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &metrics); err != nil {
		t.Fatal(err)
	}
	for _, scope := range metrics.ScopeMetrics {
		for _, sample := range scope.Metrics {
			if sample.Name != "maestro_mqtt_consumer_health_checks_total" {
				continue
			}
			sum, ok := sample.Data.(metricdata.Sum[int64])
			if !ok || len(sum.DataPoints) != 2 {
				t.Fatalf("health metric=%#v, want two outcomes", sample.Data)
			}
			outcomes := make(map[string]int64)
			for _, point := range sum.DataPoints {
				label, found := point.Attributes.Value(attribute.Key("outcome"))
				if !found || point.Attributes.Len() != 1 {
					t.Fatalf("health sample missing outcome label: %#v", point)
				}
				outcomes[label.AsString()] = point.Value
			}
			if len(outcomes) != 2 || outcomes["error"] != 1 || outcomes["config_changed"] != 1 {
				t.Fatalf("health outcomes = %#v, want one error and one config_changed", outcomes)
			}
			return
		}
	}
	t.Fatal("missing MQTT consumer health metric")
}
