// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

const (
	MetricTenantInfo                     = "maestro_tenant_info"
	MetricTenantInfoLastUpdatedTimestamp = MetricTenantInfo + TimestampMetricSuffix
	tenantInfoRefreshInterval            = time.Hour
	tenantInfoRefreshTimeout             = 5 * time.Second
	tenantInfoInitialRetryInterval       = time.Minute
	tenantInfoMaxInitialRetryInterval    = 5 * time.Minute
)

type tenantLister interface {
	List(context.Context, *tenantstore.TenantFilter) ([]*tenantstore.Tenant, error)
}

// TenantInfoMetricConfig configures the tenant inventory exported by Remediation Orchestrator.
type TenantInfoMetricConfig struct {
	Logger                 *slog.Logger
	Store                  tenantLister
	Multitenant            bool
	DefaultTenantID        string
	SingleTenantDatacenter string
	SingleTenantCSP        string
}

type tenantInfoObservation struct {
	tenantID          string
	tenantDisplayName string
	datacenter        string
	csp               string
}

type tenantInfoSnapshot struct {
	observations []tenantInfoObservation
	lastUpdated  time.Time
}

type tenantInfoInventory struct {
	logger                  *slog.Logger
	store                   tenantLister
	defaultTenantID         string
	refreshTimeout          time.Duration
	refreshInterval         time.Duration
	initialRetryInterval    time.Duration
	maxInitialRetryInterval time.Duration
	snapshotValue           atomic.Pointer[tenantInfoSnapshot]
}

// TenantInfoMetric owns the tenant inventory metric and its background refresh.
type TenantInfoMetric struct {
	inventory   *tenantInfoInventory
	multitenant bool

	lifecycleMu sync.Mutex
	cancel      context.CancelFunc
	done        chan struct{}
	stopped     bool
}

// NewTenantInfoMetric registers an observable gauge that reports every active tenant.
// The platform collector enriches each observation with the Kubernetes namespace and
// cluster context of the Remediation Orchestrator pod before exporting it.
func NewTenantInfoMetric(meterProvider metric.MeterProvider, cfg TenantInfoMetricConfig) (*TenantInfoMetric, error) {
	if meterProvider == nil {
		return nil, errors.New("meter provider is required")
	}
	if cfg.Logger == nil {
		return nil, errors.New("logger is required")
	}
	if strings.TrimSpace(cfg.DefaultTenantID) == "" {
		return nil, errors.New("default tenant ID is required")
	}
	if cfg.Multitenant && cfg.Store == nil {
		return nil, errors.New("tenant store is required in multitenant mode")
	}
	if !cfg.Multitenant && strings.TrimSpace(cfg.SingleTenantDatacenter) == "" {
		return nil, errors.New("datacenter is required in single-tenant mode")
	}

	inventory := &tenantInfoInventory{
		logger:                  cfg.Logger,
		store:                   cfg.Store,
		defaultTenantID:         strings.TrimSpace(cfg.DefaultTenantID),
		refreshTimeout:          tenantInfoRefreshTimeout,
		refreshInterval:         tenantInfoRefreshInterval,
		initialRetryInterval:    tenantInfoInitialRetryInterval,
		maxInitialRetryInterval: tenantInfoMaxInitialRetryInterval,
	}
	inventory.replace(nil, time.Time{})
	if !cfg.Multitenant {
		inventory.replace([]tenantInfoObservation{{
			tenantID:          strings.TrimSpace(cfg.DefaultTenantID),
			tenantDisplayName: strings.TrimSpace(cfg.DefaultTenantID),
			datacenter:        strings.TrimSpace(cfg.SingleTenantDatacenter),
			csp:               strings.TrimSpace(cfg.SingleTenantCSP),
		}}, time.Now())
	}

	meter := meterProvider.Meter(
		"maestro-tenant-info",
		metric.WithInstrumentationVersion("1.0.0"),
	)
	tenantGauge, err := meter.Int64ObservableGauge(
		MetricTenantInfo,
		metric.WithDescription("Active Remediation Orchestrator tenants and their deployment coordinates."),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", MetricTenantInfo, err)
	}
	freshnessGauge, err := meter.Float64ObservableGauge(
		MetricTenantInfoLastUpdatedTimestamp,
		metric.WithDescription("Unix timestamp in seconds that confirms tenant inventory freshness."),
		metric.WithUnit("s"),
	)
	if err != nil {
		return nil, fmt.Errorf("register %s: %w", MetricTenantInfoLastUpdatedTimestamp, err)
	}

	_, err = meter.RegisterCallback(func(_ context.Context, observer metric.Observer) error {
		snapshot := inventory.snapshot()
		for _, observation := range snapshot.observations {
			observer.ObserveInt64(tenantGauge, 1, metric.WithAttributes(
				attribute.String("tenant", observation.tenantID),
				attribute.String("tenant_display_name", observation.tenantDisplayName),
				attribute.String("datacenter_name", observation.datacenter),
				attribute.String("csp", observation.csp),
			))
		}
		lastUpdated := snapshot.lastUpdated
		if !cfg.Multitenant {
			lastUpdated = time.Now()
		}
		if !lastUpdated.IsZero() {
			observer.ObserveFloat64(freshnessGauge, float64(lastUpdated.UnixNano())/1e9)
		}
		return nil
	}, tenantGauge, freshnessGauge)
	if err != nil {
		return nil, fmt.Errorf("register tenant info callback: %w", err)
	}

	return &TenantInfoMetric{
		inventory:   inventory,
		multitenant: cfg.Multitenant,
	}, nil
}

// Start starts the background tenant inventory refresh in multitenant mode.
func (m *TenantInfoMetric) Start(ctx context.Context) {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	if !m.multitenant || m.cancel != nil || m.stopped {
		return
	}

	refreshCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.done = make(chan struct{})
	go func() {
		defer close(m.done)
		m.inventory.run(refreshCtx)
	}()
}

// Shutdown stops the background refresh and waits for it to exit.
func (m *TenantInfoMetric) Shutdown() {
	m.lifecycleMu.Lock()
	if m.stopped {
		m.lifecycleMu.Unlock()
		return
	}
	m.stopped = true
	cancel := m.cancel
	done := m.done
	m.lifecycleMu.Unlock()

	if cancel != nil {
		cancel()
		<-done
	}
}

func (i *tenantInfoInventory) run(ctx context.Context) {
	retryInterval := i.initialRetryInterval
	for !i.refreshAndLog(ctx) {
		if !waitForTenantInfoRefresh(ctx, retryInterval) {
			return
		}
		retryInterval = min(retryInterval*2, i.maxInitialRetryInterval)
	}

	ticker := time.NewTicker(i.refreshInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			i.refreshAndLog(ctx)
		}
	}
}

func (i *tenantInfoInventory) refreshAndLog(ctx context.Context) bool {
	if err := i.refresh(ctx); err != nil && ctx.Err() == nil {
		i.logger.WarnContext(ctx, "failed to refresh tenant info inventory",
			slog.Any("error", err))
		return false
	}
	return ctx.Err() == nil
}

func waitForTenantInfoRefresh(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (i *tenantInfoInventory) refresh(ctx context.Context) error {
	refreshCtx, cancel := context.WithTimeout(ctx, i.refreshTimeout)
	defer cancel()

	active := tenantstore.TenantStatusActive
	tenants, err := i.store.List(refreshCtx, &tenantstore.TenantFilter{Status: &active})
	if err != nil {
		return fmt.Errorf("list active tenants for %s: %w", MetricTenantInfo, err)
	}

	observations := make([]tenantInfoObservation, 0, len(tenants))
	for _, tenantRecord := range tenants {
		tenantID := strings.TrimSpace(stringValue(tenantRecord.ID))
		if tenantID == i.defaultTenantID {
			continue
		}
		if tenantID == "" {
			i.logger.WarnContext(refreshCtx, "skipping active tenant with no tenant ID",
				slog.String("tenant_uuid", tenantRecord.UUID.String()))
			continue
		}
		datacenter := strings.TrimSpace(stringValue(tenantRecord.ClusterName))
		if datacenter == "" {
			i.logger.WarnContext(refreshCtx, "skipping active tenant with no datacenter",
				slog.String("tenant_id", tenantID),
				slog.String("tenant_uuid", tenantRecord.UUID.String()))
			continue
		}
		displayName := strings.TrimSpace(stringValue(tenantRecord.DisplayName))
		if displayName == "" {
			displayName = tenantID
		}
		observations = append(observations, tenantInfoObservation{
			tenantID:          tenantID,
			tenantDisplayName: displayName,
			datacenter:        datacenter,
			csp:               strings.TrimSpace(stringValue(tenantRecord.CSP)),
		})
	}

	sort.Slice(observations, func(i, j int) bool {
		return observations[i].tenantID < observations[j].tenantID
	})
	i.replace(observations, time.Now())
	return nil
}

func (i *tenantInfoInventory) replace(observations []tenantInfoObservation, lastUpdated time.Time) {
	i.snapshotValue.Store(&tenantInfoSnapshot{
		observations: observations,
		lastUpdated:  lastUpdated,
	})
}

func (i *tenantInfoInventory) snapshot() *tenantInfoSnapshot {
	return i.snapshotValue.Load()
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
