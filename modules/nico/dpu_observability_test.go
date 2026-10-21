// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
)

func dpuMetricReader(t *testing.T) (*sdkmetric.ManualReader, metric.Meter) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return reader, provider.Meter("test-dpu")
}

func assertDpuCounter(t *testing.T, reader *sdkmetric.ManualReader, name string, wantTags map[string]string) {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatal(err)
	}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || len(sum.DataPoints) != 1 {
				t.Fatalf("%s = %#v; want one counter point", name, m.Data)
			}
			point := sum.DataPoints[0]
			if point.Value != 1 {
				t.Fatalf("%s = %d; want exactly one outcome", name, point.Value)
			}
			for key, want := range wantTags {
				got, ok := point.Attributes.Value(attribute.Key(key))
				if !ok || got.AsString() != want {
					t.Fatalf("%s attributes = %v; want %s=%s", name, point.Attributes, key, want)
				}
			}
			for _, attr := range point.Attributes.ToSlice() {
				switch string(attr.Key) {
				case "host_machine_id", "dpu_machine_id", "incident_key", "workflow_id", "run_id", "site_id", "reason":
					t.Fatalf("identity or unbounded reason leaked into metrics: %v", point.Attributes)
				}
			}
			return
		}
	}
	t.Fatalf("missing metric %s", name)
}

func TestDpuActionAuditCorrelatesRejectedRequest(t *testing.T) {
	reader, meter := dpuMetricReader(t)
	counter, err := meter.Int64Counter("maestro_nico_dpu_power_requests_total")
	if err != nil {
		t.Fatal(err)
	}
	var records bytes.Buffer
	suite := &testsuite.WorkflowTestSuite{}
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.NewJSONHandler(&records, nil))))
	env := suite.NewTestActivityEnvironment()
	a := &activities{metrics: nicoActivityMetrics{dpuPowerRequests: counter}, halls: []dataHallEntry{{cluster: "hall", siteID: "site-1"}}}
	env.RegisterActivity(a.DpuPowerActivity)
	_, err = env.ExecuteActivity(a.DpuPowerActivity, DpuPowerArgs{DataHall: "hall", IncidentKey: "incident-1", DpuTargetRequest: DpuTargetRequest{HostMachineID: "host-1", DpuMachineID: "dpu-1", SiteID: "site-1"}})
	if err == nil {
		t.Fatal("disabled request accepted")
	}
	assertDpuCounter(t, reader, "maestro_nico_dpu_power_requests_total", map[string]string{"outcome": "rejected", "stage": "preflight"})
	decoder := json.NewDecoder(&records)
	for {
		var record map[string]any
		if err := decoder.Decode(&record); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if record["msg"] != dpuAuditEvent {
			continue
		}
		for key, want := range map[string]string{"operation": "restart", "outcome": "rejected", "stage": "preflight", "host_machine_id": "host-1", "dpu_machine_id": "dpu-1", "incident_key": "incident-1", "site_id": "site-1"} {
			if record[key] != want {
				t.Fatalf("audit %s=%v, want %s", key, record[key], want)
			}
		}
		for _, key := range []string{"workflow_id", "activity_id"} {
			if value, ok := record[key].(string); !ok || value == "" {
				t.Fatalf("missing Temporal correlation %s: %v", key, record)
			}
		}
		return
	}
	t.Fatal("missing structured DPU action audit")
}

func assertDpuRecoveryTimer(t *testing.T, reader *sdkmetric.ManualReader, outcome string) {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatal(err)
	}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "maestro_nico_dpu_recovery_duration_seconds" {
				continue
			}
			histogram, ok := m.Data.(metricdata.Histogram[float64])
			if !ok || len(histogram.DataPoints) != 1 {
				t.Fatalf("recovery timer = %#v; want one observation", m.Data)
			}
			point := histogram.DataPoints[0]
			label, found := point.Attributes.Value(attribute.Key("outcome"))
			if point.Count != 1 || point.Sum < 0 || point.Sum > 11 || !found || label.AsString() != outcome {
				t.Fatalf("recovery duration = %#v; want one bounded sample for %s", point, outcome)
			}
			return
		}
	}
	t.Fatal("missing recovery duration metric")
}
