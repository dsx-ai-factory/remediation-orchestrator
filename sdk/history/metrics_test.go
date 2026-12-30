// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/telemetry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func newHistoryMetricReader(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(telemetry.WithContextAttributes(provider, tenantcontext.MetricAttributesFromContext))
	t.Cleanup(func() {
		otel.SetMeterProvider(previous)
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return reader
}

func collectHistoryMetric(t *testing.T, reader *sdkmetric.ManualReader) metricdata.Sum[int64] {
	t.Helper()
	var resource metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &resource); err != nil {
		t.Fatal(err)
	}
	for _, scope := range resource.ScopeMetrics {
		for _, measurement := range scope.Metrics {
			if measurement.Name != "maestro_history_events_total" {
				continue
			}
			if scope.Scope.Name != "maestro-history-metrics" || scope.Scope.Version != "1.0.0" || measurement.Description != "Total number of history events recorded by event type" {
				t.Fatalf("history metric identity changed: scope=%+v metric=%+v", scope.Scope, measurement)
			}
			counter, ok := measurement.Data.(metricdata.Sum[int64])
			if !ok || !counter.IsMonotonic {
				t.Fatalf("history events must remain a counter: %+v", measurement.Data)
			}
			return counter
		}
	}
	t.Fatal("history event counter was not recorded")
	return metricdata.Sum[int64]{}
}

func TestAppendRecordsWriteAttemptMetrics(t *testing.T) {
	reader := newHistoryMetricReader(t)
	pool := dbtest.NewMaestroTestDB(t)
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), "11111111-1111-1111-1111-111111111111")
	ctx = tenantcontext.WithTenantIDInContext(ctx, "test-tenant")
	record := &Record{Hostname: "node-001", EventType: SEEN, Tags: map[string]string{
		"model": "test-model", "failure": "test-failure", "resolved": "false", "status": "PASS",
		"ticket": "TICKET-1",
	}}
	for range 2 {
		// Independent SDK stores must share the counter without a module or observer.
		if _, err := NewStore(pool).Append(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := NewStore(tx).Append(ctx, &Record{Hostname: record.Hostname, EventType: UNSEEN}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(pool).Append(ctx, &Record{Hostname: record.Hostname, EventType: "invalid-event"}); err == nil {
		t.Fatal("expected invalid event write to fail")
	}
	if _, err := NewStore(pool).Append(ctx, nil); err == nil {
		t.Fatal("expected nil record to fail before a write attempt")
	}
	if count, err := NewStore(pool).TotalCount(ctx); err != nil || count != 2 {
		t.Fatalf("committed events=%d error=%v, want two", count, err)
	}

	wantCounts := map[string]int64{SEEN: 2, UNSEEN: 1, "invalid-event": 1}
	data := collectHistoryMetric(t, reader)
	if len(data.DataPoints) != len(wantCounts) {
		t.Fatalf("metric series=%d, want %d", len(data.DataPoints), len(wantCounts))
	}
	for _, point := range data.DataPoints {
		eventType, _ := point.Attributes.Value("event_type")
		if want, ok := wantCounts[eventType.AsString()]; !ok || point.Value != want {
			t.Fatalf("event type %q count=%d, want %d", eventType.AsString(), point.Value, want)
		}
		attrs := []attribute.KeyValue{attribute.String("event_type", eventType.AsString()), attribute.String("tenant", "test-tenant")}
		if eventType.AsString() == SEEN {
			for _, key := range []string{"model", "failure", "resolved", "status"} {
				attrs = append(attrs, attribute.String(key, record.Tags[key]))
			}
		}
		want := attribute.NewSet(attrs...)
		if !point.Attributes.Equals(&want) {
			t.Fatalf("event type %s labels=%v, want %v", eventType.AsString(), point.Attributes, want)
		}
	}
}
