// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package grafana

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type metrics struct {
	meter            metric.Meter
	webhooksReceived metric.Int64Counter
	alertsReceived   metric.Int64Counter
	workflowsStarted metric.Int64Counter
}

func newMetrics() *metrics {
	m := &metrics{
		meter: otel.GetMeterProvider().Meter("maestro-grafana"),
	}
	m.defineMetrics()
	return m
}

func (m *metrics) defineMetrics() {
	m.webhooksReceived, _ = m.meter.Int64Counter(
		"maestro_grafana_webhooks_received_total",
		metric.WithDescription("Total Grafana webhook requests received"),
	)
	m.alertsReceived, _ = m.meter.Int64Counter(
		"maestro_grafana_alerts_received_total",
		metric.WithDescription("Total Grafana alerts received"),
	)
	m.workflowsStarted, _ = m.meter.Int64Counter(
		"maestro_grafana_workflows_started_total",
		metric.WithDescription("Total workflows started from Grafana alerts"),
	)
}

// RecordWebhook records metrics for a webhook request.
func (m *metrics) RecordWebhook(ctx context.Context, orgID int64, status string, alertCount, workflowCount int) {
	attrs := metric.WithAttributes(
		attribute.Int64("org_id", orgID),
		attribute.String("status", status),
	)
	m.webhooksReceived.Add(ctx, 1, attrs)
	m.alertsReceived.Add(ctx, int64(alertCount), attrs)
	m.workflowsStarted.Add(ctx, int64(workflowCount), attrs)
}
