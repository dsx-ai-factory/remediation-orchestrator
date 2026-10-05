// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasm

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	metricJiraSMCreateRequestCount = "maestro_jirasm_create_request"
)

type metrics struct {
	meter                metric.Meter
	attrs                []attribute.KeyValue
	createRequestCounter metric.Int64Counter
}

func NewMetrics(datacenter string, serviceDeskID int, requestTypeID int) *metrics {
	mp := otel.GetMeterProvider()
	meter := mp.Meter(
		"maestro-jirasm-metrics",
		metric.WithInstrumentationVersion("1.0.0"),
	)

	attrs := []attribute.KeyValue{
		attribute.String("datacenter_name", datacenter),
		attribute.Int("service_desk_id", serviceDeskID),
		attribute.Int("request_type_id", requestTypeID),
	}

	m := &metrics{
		meter: meter,
		attrs: attrs,
	}

	return m
}

func (m *metrics) DefineMetrics() error {
	createRequestCounter, err := m.meter.Int64Counter(
		metricJiraSMCreateRequestCount,
		metric.WithDescription("Number of Jira Service Management requests created"),
	)
	if err != nil {
		return err
	}

	m.createRequestCounter = createRequestCounter

	return nil
}

func (m *metrics) RecordCreateRequest(ctx context.Context, clusterID string) {
	attrs := append(m.attrs, attribute.String("cluster_id", clusterID))
	m.createRequestCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
}
