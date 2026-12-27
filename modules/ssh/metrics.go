// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"context"
	"fmt"
	"sync/atomic"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sshexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type metrics struct {
	meter                           metric.Meter
	attrs                           []attribute.KeyValue
	openedSSHConnectionCounter      metric.Int64Counter
	closedSSHConnectionCounter      metric.Int64Counter
	currentOpenSSHConnectionGauge   metric.Int64UpDownCounter
	connectionFailureCounter        metric.Int64Counter
	connectionTimeoutCounter        metric.Int64Counter
	activitiesInFlightGauge         metric.Int64UpDownCounter
	cancellationCleanupCounter      metric.Int64Counter
	teleportLabelResolutionDuration metric.Float64Histogram
	teleportDialDuration            metric.Float64Histogram
	nativeDialDuration              metric.Float64Histogram
	directEstablishmentDuration     metric.Float64Histogram
	openedCount                     int64 // Same number as openSSHConnectionCounter, but for querying purposes
	closedCount                     int64 // Same number as closeSSHConnectionCounter, but for querying purposes
	currentOpenCount                int64 // Same number as currentOpenSSHConnectionGauge, but for querying purposes
}

func NewMetrics(datacenter string) *metrics {
	mp := otel.GetMeterProvider()
	meter := mp.Meter(
		"maestro-ssh-metrics",
		metric.WithInstrumentationVersion("1.0.0"),
	)

	attrs := []attribute.KeyValue{
		attribute.String("datacenter_name", datacenter),
	}

	m := &metrics{
		meter: meter,
		attrs: attrs,
	}

	// Initialize the counters
	m.defineMetrics()

	return m
}

func (m *metrics) defineMetrics() error {
	openedCounter, err := m.meter.Int64Counter(
		"maestro_ssh_connections_opened_total",
		metric.WithDescription("Total number of SSH connections opened"),
	)
	if err != nil {
		return err
	}
	m.openedSSHConnectionCounter = openedCounter

	closedCounter, err := m.meter.Int64Counter(
		"maestro_ssh_connections_closed_total",
		metric.WithDescription("Total number of SSH connections closed"),
	)
	if err != nil {
		return err
	}
	m.closedSSHConnectionCounter = closedCounter

	currentlyOpenGauge, err := m.meter.Int64UpDownCounter(
		"maestro_ssh_connections_currently_open",
		metric.WithDescription("Current number of open SSH connections at a Remediation Orchestrator instance - individual values can be negative and must be aggregated"),
	)
	if err != nil {
		return err
	}
	m.currentOpenSSHConnectionGauge = currentlyOpenGauge

	connectionFailures, err := m.meter.Int64Counter(
		"maestro_ssh_connection_failures_total",
		metric.WithDescription("Total SSH connection failures, broken down by error category"),
	)
	if err != nil {
		return err
	}
	m.connectionFailureCounter = connectionFailures

	connectionTimeouts, err := m.meter.Int64Counter(
		"maestro_ssh_connection_timeouts_total",
		metric.WithDescription("Total SSH activities that failed after exhausting the connection retry budget"),
	)
	if err != nil {
		return err
	}
	m.connectionTimeoutCounter = connectionTimeouts

	activitiesInFlight, err := m.meter.Int64UpDownCounter(
		"maestro_ssh_activities_in_flight",
		metric.WithDescription("Number of SSH activities currently executing across all workflows on this worker"),
	)
	if err != nil {
		return err
	}
	m.activitiesInFlightGauge = activitiesInFlight

	cancellationCleanup, err := m.meter.Int64Counter(
		"maestro_ssh_cancellation_cleanup_total",
		metric.WithDescription("Total SSH cancellation cleanup attempts by outcome"),
	)
	if err != nil {
		return err
	}
	m.cancellationCleanupCounter = cancellationCleanup

	networkLatencyBuckets := sshexec.NetworkLatencyBucketBoundaries

	labelResolutionDuration, err := m.meter.Float64Histogram(
		"maestro_ssh_teleport_label_resolution_duration_seconds",
		metric.WithDescription("Duration of Teleport label resolution in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(networkLatencyBuckets...),
	)
	if err != nil {
		return err
	}
	m.teleportLabelResolutionDuration = labelResolutionDuration

	dialDuration, err := m.meter.Float64Histogram(
		"maestro_ssh_teleport_dial_duration_seconds",
		metric.WithDescription("Duration of Teleport dial (connection establishment) in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(networkLatencyBuckets...),
	)
	if err != nil {
		return err
	}
	m.teleportDialDuration = dialDuration

	nativeDialDuration, err := m.meter.Float64Histogram(
		"maestro_ssh_native_dial_duration_seconds",
		metric.WithDescription("Duration of the target TCP connection, excluding SSH handshake and authentication, in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(networkLatencyBuckets...),
	)
	if err != nil {
		return err
	}
	m.nativeDialDuration = nativeDialDuration
	directEstablishmentDuration, err := m.meter.Float64Histogram(
		"maestro_ssh_direct_establishment_duration_seconds",
		metric.WithDescription("Duration of direct TCP connection, SSH handshake and authentication in seconds"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(networkLatencyBuckets...),
	)
	if err != nil {
		return err
	}
	m.directEstablishmentDuration = directEstablishmentDuration

	return nil
}

// baseAttrs returns the module-scoped attributes plus the tenant the recording
// belongs to. The tenant is read per recording rather than captured in
// NewMetrics because a module instance is built per tenant config, and only
// the activity context carries the tenant identity.
func (m *metrics) baseAttrs(ctx context.Context, extra int) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, len(m.attrs)+extra+1)
	attrs = append(attrs, m.attrs...)
	return append(attrs, attribute.String("tenant", tenantcontext.ResolveMetricTenant(tenantcontext.ExecutionTenantIdentityFromContext(ctx))))
}

// detachedTenantContext carries the tenant onto a context that outlives the
// activity. Connection closes and tunnel traffic are recorded after the
// activity context is gone; without this the close half of a connection pair
// would land on a different time series than the open half and the
// currently-open up/down counter would never return to zero per tenant.
func detachedTenantContext(ctx context.Context) context.Context {
	tenantIdentity := tenantcontext.ExecutionTenantIdentityFromContext(ctx)
	detached := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantIdentity.TenantUUID)
	return tenantcontext.WithTenantIDInContext(detached, tenantIdentity.TenantID)
}

type recordSSHConnectionMetricsArgs struct {
	ConnectionEvent string            // "open" or "close"
	Attributes      map[string]string // Additional attributes for the metric
}

type recordSSHConnectionMetricsResult struct{}

func (m *metrics) RecordSSHConnection(ctx context.Context, args recordSSHConnectionMetricsArgs) (*recordSSHConnectionMetricsResult, error) {
	attrs := m.baseAttrs(ctx, len(args.Attributes))
	for attributeName, attributeValue := range args.Attributes {
		attrs = append(attrs, attribute.String(attributeName, attributeValue))
	}

	switch args.ConnectionEvent {
	case "open":
		m.openedSSHConnectionCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
		m.currentOpenSSHConnectionGauge.Add(ctx, 1, metric.WithAttributes(attrs...))
		atomic.AddInt64(&m.openedCount, 1)
		atomic.AddInt64(&m.currentOpenCount, 1)
	case "close":
		m.closedSSHConnectionCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
		m.currentOpenSSHConnectionGauge.Add(ctx, -1, metric.WithAttributes(attrs...))
		atomic.AddInt64(&m.closedCount, 1)
		atomic.AddInt64(&m.currentOpenCount, -1)
	default:
		return nil, fmt.Errorf("invalid connection type: %s", args.ConnectionEvent)
	}

	return &recordSSHConnectionMetricsResult{}, nil
}

type recordLabelResolutionDurationArgs struct {
	DurationSeconds float64 // Duration of the label resolution in seconds
	Success         bool    // Whether the resolution was successful
	ProxyAddress    string  // Teleport proxy address (low cardinality)
}

func (m *metrics) RecordLabelResolutionDuration(ctx context.Context, args recordLabelResolutionDurationArgs) {
	attrs := m.baseAttrs(ctx, 2)
	attrs = append(attrs, attribute.Bool("success", args.Success))
	if args.ProxyAddress != "" {
		attrs = append(attrs, attribute.String("proxy_address", args.ProxyAddress))
	}

	m.teleportLabelResolutionDuration.Record(ctx, args.DurationSeconds, metric.WithAttributes(attrs...))
}

type recordDialDurationArgs struct {
	DurationSeconds float64 // Duration of the dial operation in seconds
	Success         bool    // Whether the dial was successful
	ProxyAddress    string  // Teleport proxy address (low cardinality)
	ErrorCategory   string  // Classification of the connection error (empty on success)
}

func (m *metrics) RecordDialDuration(ctx context.Context, args recordDialDurationArgs) {
	attrs := m.baseAttrs(ctx, 3)
	attrs = append(attrs, attribute.Bool("success", args.Success))
	if args.ProxyAddress != "" {
		attrs = append(attrs, attribute.String("proxy_address", args.ProxyAddress))
	}
	if args.ErrorCategory != "" {
		attrs = append(attrs, attribute.String("error_category", args.ErrorCategory))
	}

	m.teleportDialDuration.Record(ctx, args.DurationSeconds, metric.WithAttributes(attrs...))
}

type recordNativeDialDurationArgs struct {
	DurationSeconds float64 // Duration of the dial operation in seconds
	Success         bool    // Whether the dial was successful
	JumpboxHost     string  // Jumpbox host (low cardinality)
	ErrorCategory   string  // Classification of the connection error (empty on success)
}

func (m *metrics) RecordNativeDialDuration(ctx context.Context, args recordNativeDialDurationArgs) {
	attrs := m.baseAttrs(ctx, 3)
	attrs = append(attrs, attribute.Bool("success", args.Success))
	if args.JumpboxHost != "" {
		attrs = append(attrs, attribute.String("jumpbox_host", args.JumpboxHost))
	}
	if args.ErrorCategory != "" {
		attrs = append(attrs, attribute.String("error_category", args.ErrorCategory))
	}

	m.nativeDialDuration.Record(ctx, args.DurationSeconds, metric.WithAttributes(attrs...))
}

type recordDirectEstablishmentDurationArgs struct {
	DurationSeconds float64
	Success         bool
	ErrorCategory   string
}

func (m *metrics) RecordDirectEstablishmentDuration(ctx context.Context, args recordDirectEstablishmentDurationArgs) {
	attrs := append(m.baseAttrs(ctx, 2), attribute.Bool("success", args.Success))
	if args.ErrorCategory != "" {
		attrs = append(attrs, attribute.String("error_category", args.ErrorCategory))
	}
	m.directEstablishmentDuration.Record(ctx, args.DurationSeconds, metric.WithAttributes(attrs...))
}

func (m *metrics) RecordConnectionFailure(ctx context.Context, errorCategory string) {
	attrs := m.baseAttrs(ctx, 1)
	attrs = append(attrs, attribute.String("error_category", errorCategory))
	m.connectionFailureCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
}

func (m *metrics) RecordConnectionTimeout(ctx context.Context, errorCategory string, useTeleport bool) {
	attrs := m.baseAttrs(ctx, 2)
	attrs = append(attrs,
		attribute.String("error_category", errorCategory),
		attribute.Bool("teleport", useTeleport),
	)
	m.connectionTimeoutCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
}

func (m *metrics) RecordActivityStart(ctx context.Context) {
	m.activitiesInFlightGauge.Add(ctx, 1, metric.WithAttributes(m.baseAttrs(ctx, 0)...))
}

func (m *metrics) RecordActivityEnd(ctx context.Context) {
	m.activitiesInFlightGauge.Add(ctx, -1, metric.WithAttributes(m.baseAttrs(ctx, 0)...))
}

func (m *metrics) RecordCancellationCleanup(ctx context.Context, outcome string) {
	attrs := append(m.baseAttrs(ctx, 1), attribute.String("outcome", outcome))
	m.cancellationCleanupCounter.Add(ctx, 1, metric.WithAttributes(attrs...))
}

func (m *metrics) GetOpenedCount() int64 {
	return atomic.LoadInt64(&m.openedCount)
}

func (m *metrics) GetClosedCount() int64 {
	return atomic.LoadInt64(&m.closedCount)
}

func (m *metrics) GetCurrentOpenCount() int64 {
	return atomic.LoadInt64(&m.currentOpenCount)
}
