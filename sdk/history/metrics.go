// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// RecordWriteAttempt preserves history metrics for writers that use custom SQL.
// Append calls it automatically; callers must not count the same write twice.
// Failed and rolled-back writes remain counted, matching the existing counter.
func RecordWriteAttempt(ctx context.Context, record *Record) {
	// Stores can exist before telemetry is configured; bind to the active provider.
	counter, err := otel.Meter("maestro-history-metrics", metric.WithInstrumentationVersion("1.0.0")).Int64Counter(
		"maestro_history_events_total",
		metric.WithDescription("Total number of history events recorded by event type"),
	)
	if err != nil {
		otel.Handle(fmt.Errorf("create history event counter: %w", err))
		return
	}

	attrs := []attribute.KeyValue{}
	if record.EventType != "" {
		attrs = append(attrs, attribute.String("event_type", record.EventType))
	}
	if record.ClusterID != "" {
		attrs = append(attrs, attribute.String("cluster_id", record.ClusterID))
	}
	for _, tagKey := range []string{"model", "failure", "resolved", "status"} {
		if value := record.Tags[tagKey]; value != "" {
			attrs = append(attrs, attribute.String(tagKey, value))
		}
	}
	counter.Add(ctx, 1, metric.WithAttributes(attrs...))
}
