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
	"testing"

	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type disconnectedMQTTClient struct{ *mockMQTTClient }

func (*disconnectedMQTTClient) IsConnectionOpen() bool { return false }

func TestConsumerHealthMeasuresTransportWithoutIncidents(t *testing.T) {
	for _, outcome := range []string{"connected", "disconnected", "error"} {
		t.Run(outcome, func(t *testing.T) {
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
			m := &Module{cfg: &ModuleConfig{}, logger: slogt.New(t), consumerHealthChecks: counter}
			if outcome != "error" {
				registry := newTestRegistry(t, newMockMQTTClient(), &mockTemporalClient{}, nil)
				if outcome == "disconnected" {
					registry.setClient(&disconnectedMQTTClient{newMockMQTTClient()})
				}
				m.registry = registry
			}
			_, checkErr := m.ensureConnectedActivity(context.Background(), ensureConnectedArgs{})
			if (checkErr != nil) != (outcome == "error") {
				t.Fatalf("health activity error=%v, outcome=%s", checkErr, outcome)
			}
			var metrics metricdata.ResourceMetrics
			if err := reader.Collect(context.Background(), &metrics); err != nil {
				t.Fatal(err)
			}
			for _, scope := range metrics.ScopeMetrics {
				for _, m := range scope.Metrics {
					if m.Name != "maestro_mqtt_consumer_health_checks_total" {
						continue
					}
					sum, ok := m.Data.(metricdata.Sum[int64])
					if !ok || len(sum.DataPoints) != 1 {
						t.Fatalf("health metric=%#v", m.Data)
					}
					point := sum.DataPoints[0]
					label, found := point.Attributes.Value(attribute.Key("outcome"))
					if !found || label.AsString() != outcome || point.Attributes.Len() != 1 || point.Value != 1 {
						t.Fatalf("health sample=%#v, want only outcome=%s counted once", point, outcome)
					}
					return
				}
			}
			t.Fatal("missing MQTT consumer health metric")
		})
	}
}
