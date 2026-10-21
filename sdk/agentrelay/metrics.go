// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agentrelay

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	protocolREST        = "rest"
	protocolGRPC        = "grpc"
	maxLoggedValueBytes = 512
	truncatedLogSuffix  = "...[truncated]"
)

var recordedRESTMethods = []string{
	http.MethodDelete,
	http.MethodGet,
	http.MethodHead,
	http.MethodOptions,
	http.MethodPatch,
	http.MethodPost,
	http.MethodPut,
}

// Metrics keeps REST and gRPC on the same bounded-cardinality attribute contract.
type Metrics struct {
	requests              metric.Int64Counter
	duration              metric.Float64Histogram
	upstreamRequests      metric.Int64Counter
	mtlsHandshakeFailures metric.Int64Counter
}

// NewMetrics accepts a provider so bootstrap and tests can control exporter lifecycle
// without mutating OpenTelemetry's global provider.
func NewMetrics(provider metric.MeterProvider) (*Metrics, error) {
	if provider == nil {
		return nil, fmt.Errorf("meter provider is required")
	}
	meter := provider.Meter("remediation-orchestrator-relay-agent", metric.WithInstrumentationVersion("1.0.0"))
	requests, err := meter.Int64Counter(
		"remediation_orchestrator_agent_requests_total",
		metric.WithDescription("Total requests completed by the Remediation Orchestrator Agent."),
	)
	if err != nil {
		return nil, fmt.Errorf("create relay request counter: %w", err)
	}
	duration, err := meter.Float64Histogram(
		"remediation_orchestrator_agent_request_duration_seconds",
		metric.WithDescription("Remediation Orchestrator Agent request duration in seconds."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
	if err != nil {
		return nil, fmt.Errorf("create relay request duration histogram: %w", err)
	}
	upstreamRequests, err := meter.Int64Counter(
		"remediation_orchestrator_agent_upstream_requests_total",
		metric.WithDescription("Total requests the Remediation Orchestrator Agent sent to an upstream service."),
	)
	if err != nil {
		return nil, fmt.Errorf("create upstream request counter: %w", err)
	}
	mtlsHandshakeFailures, err := meter.Int64Counter(
		"remediation_orchestrator_agent_mtls_handshake_failures_total",
		metric.WithDescription("Total failed client mTLS handshakes observed by the Remediation Orchestrator Agent."),
	)
	if err != nil {
		return nil, fmt.Errorf("create mTLS handshake failure counter: %w", err)
	}
	return &Metrics{
		requests:              requests,
		duration:              duration,
		upstreamRequests:      upstreamRequests,
		mtlsHandshakeFailures: mtlsHandshakeFailures,
	}, nil
}

func (m *Metrics) observeDownstreamRequest(ctx context.Context, protocol, operation, status string, duration time.Duration) {
	attrs := metric.WithAttributes(
		attribute.String("protocol", protocol),
		attribute.String("operation", operation),
		attribute.String("status", status),
	)
	m.requests.Add(ctx, 1, attrs)
	m.duration.Record(ctx, duration.Seconds(), attrs)
}

func (m *Metrics) observeUpstreamRequest(ctx context.Context, protocol, operation, status string) {
	m.upstreamRequests.Add(ctx, 1, metric.WithAttributes(
		attribute.String("protocol", protocol),
		attribute.String("operation", operation),
		attribute.String("status", status),
	))
}

// RecordMTLSHandshakeFailure gives both listeners one bounded failure signal
// without coupling their TLS implementations to the metrics exporter.
func (m *Metrics) RecordMTLSHandshakeFailure(protocol string) {
	m.mtlsHandshakeFailures.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("protocol", protocol),
	))
}

func boundedLogValue(value string) string {
	if len(value) <= maxLoggedValueBytes {
		return value
	}
	limit := maxLoggedValueBytes - len(truncatedLogSuffix)
	return strings.ToValidUTF8(value[:limit], "") + truncatedLogSuffix
}

func restOperation(method string) string {
	method = strings.ToUpper(method)
	for _, recordedMethod := range recordedRESTMethods {
		if method == recordedMethod {
			return method
		}
	}
	return "OTHER"
}

func restStatus(relayStatus, upstreamStatus int) string {
	if relayStatus >= http.StatusBadRequest {
		return strconv.Itoa(relayStatus)
	}
	if upstreamStatus != 0 {
		return strconv.Itoa(upstreamStatus)
	}
	return strconv.Itoa(relayStatus)
}
