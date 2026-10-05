// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package recidivism

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	metricRecidivousHostFailureTotal = "maestro_recidivous_host_detected_total"
)

type metrics struct {
	meter                        metric.Meter
	attrs                        []attribute.KeyValue
	recidivousHostFailureCounter metric.Int64Counter
}

func NewMetrics(datacenter string) *metrics {
	mp := otel.GetMeterProvider()
	meter := mp.Meter(
		"maestro-recidivism-metrics",
		metric.WithInstrumentationVersion("1.0.0"),
	)

	attrs := []attribute.KeyValue{
		attribute.String("datacenter_name", datacenter),
	}

	m := &metrics{
		meter: meter,
		attrs: attrs,
	}

	return m
}

func (m *metrics) DefineMetrics() error {
	recidivousHostFailureCounter, err := m.meter.Int64Counter(
		metricRecidivousHostFailureTotal,
		metric.WithDescription("Number of redivious host detected in Breakfix workflows"),
	)
	if err != nil {
		return err
	}

	m.recidivousHostFailureCounter = recidivousHostFailureCounter

	return nil
}

func (m *metrics) RecordRecidivistHost(ctx context.Context, clusterID string, triageClass string) {
	// if metrics is not initialized, do nothing
	if m == nil {
		return
	}
	attrs := append(m.attrs, attribute.String("cluster_id", clusterID), attribute.String("triage_class", triageClass))
	m.recidivousHostFailureCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
}
