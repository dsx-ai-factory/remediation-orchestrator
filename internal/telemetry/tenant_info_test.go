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
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

const defaultTenantIDForTest = "default"

func TestTenantInfoMetricSingleTenant(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	_, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:                 slogt.New(t),
		DefaultTenantID:        defaultTenantIDForTest,
		SingleTenantDatacenter: "single-datacenter",
		SingleTenantCSP:        "example-cloud",
	})
	if err != nil {
		t.Fatalf("NewTenantInfoMetric() error = %v", err)
	}

	points := collectTenantInfoPoints(t, reader)
	if len(points) != 1 {
		t.Fatalf("tenant info points = %d, want 1", len(points))
	}
	assertTenantInfoPoint(t, points[0], map[string]string{
		"tenant":              defaultTenantIDForTest,
		"tenant_display_name": defaultTenantIDForTest,
		"datacenter_name":     "single-datacenter",
		"csp":                 "example-cloud",
	})
	var resourceMetrics metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &resourceMetrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if !containsMetric(resourceMetrics, MetricTenantInfoLastUpdatedTimestamp) {
		t.Errorf("metric collection does not contain %s", MetricTenantInfoLastUpdatedTimestamp)
	}
}

func TestTenantInfoMetricUsesCachedActiveMultitenantInventory(t *testing.T) {
	store := tenantstore.NewMockTenantStore()
	defaultTenantUUID := uuid.New()
	store.Tenants[defaultTenantUUID] = &tenantstore.Tenant{
		UUID:   defaultTenantUUID,
		ID:     stringPointer(" " + defaultTenantIDForTest + " "),
		Status: tenantstore.TenantStatusActive,
	}
	tenantA := newMetricTenant("tenant-a", "datacenter-a", "cloud-a", tenantstore.TenantStatusActive)
	tenantB := newMetricTenant("tenant-b", "datacenter-b", "cloud-b", tenantstore.TenantStatusActive)
	tenantADisplayName := "Tenant A"
	tenantA.DisplayName = &tenantADisplayName
	tenantSuspended := newMetricTenant("tenant-suspended", "datacenter-suspended", "cloud-suspended", tenantstore.TenantStatusSuspended)
	store.Tenants[tenantA.UUID] = tenantA
	store.Tenants[tenantB.UUID] = tenantB
	store.Tenants[tenantSuspended.UUID] = tenantSuspended

	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	tenantInfoMetric, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		Store:           store,
		Multitenant:     true,
		DefaultTenantID: defaultTenantIDForTest,
	})
	if err != nil {
		t.Fatalf("NewTenantInfoMetric() error = %v", err)
	}
	if refreshErr := tenantInfoMetric.inventory.refresh(t.Context()); refreshErr != nil {
		t.Fatalf("refresh() error = %v", refreshErr)
	}

	points := collectTenantInfoPoints(t, reader)
	assertTenantInfoInventory(t, points, map[string]map[string]string{
		"tenant-a": {
			"tenant":              "tenant-a",
			"tenant_display_name": "Tenant A",
			"datacenter_name":     "datacenter-a",
			"csp":                 "cloud-a",
		},
		"tenant-b": {
			"tenant":              "tenant-b",
			"tenant_display_name": "tenant-b",
			"datacenter_name":     "datacenter-b",
			"csp":                 "cloud-b",
		},
	})

	tenantA.Status = tenantstore.TenantStatusSuspended
	tenantSuspended.Status = tenantstore.TenantStatusActive
	points = collectTenantInfoPoints(t, reader)
	assertTenantInfoInventory(t, points, map[string]map[string]string{
		"tenant-a": {
			"tenant":          "tenant-a",
			"datacenter_name": "datacenter-a",
			"csp":             "cloud-a",
		},
		"tenant-b": {
			"tenant":          "tenant-b",
			"datacenter_name": "datacenter-b",
			"csp":             "cloud-b",
		},
	})
}

func TestTenantInfoMetricRefreshFailureDoesNotBlockOtherMetrics(t *testing.T) {
	store := &recordingTenantLister{
		err:    errors.New("database unavailable"),
		called: make(chan struct{}, 1),
	}
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	tenantInfoMetric, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		Store:           store,
		Multitenant:     true,
		DefaultTenantID: defaultTenantIDForTest,
	})
	if err != nil {
		t.Fatalf("NewTenantInfoMetric() error = %v", err)
	}
	tenantInfoMetric.Start(t.Context())
	t.Cleanup(tenantInfoMetric.Shutdown)

	select {
	case <-store.called:
	case <-time.After(time.Second):
		t.Fatal("tenant inventory refresh did not call the tenant store")
	}

	counter, err := meterProvider.Meter("tenant-info-test").Int64Counter("tenant_info_other_metric")
	if err != nil {
		t.Fatalf("Int64Counter() error = %v", err)
	}
	counter.Add(t.Context(), 1)
	var resourceMetrics metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &resourceMetrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if !containsMetric(resourceMetrics, "tenant_info_other_metric") {
		t.Error("metric collection does not contain tenant_info_other_metric")
	}
	if containsMetric(resourceMetrics, MetricTenantInfoLastUpdatedTimestamp) {
		t.Errorf("metric collection contains %s before a successful refresh", MetricTenantInfoLastUpdatedTimestamp)
	}
}

func TestTenantInfoMetricRetriesInitialRefreshUntilSuccess(t *testing.T) {
	tenantRecord := newMetricTenant("tenant-after-retry", "datacenter-after-retry", "cloud-after-retry", tenantstore.TenantStatusActive)
	store := &retryTenantLister{
		tenant:     tenantRecord,
		secondCall: make(chan struct{}),
	}
	tenantInfoMetric, err := NewTenantInfoMetric(sdkmetric.NewMeterProvider(), TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		Store:           store,
		Multitenant:     true,
		DefaultTenantID: defaultTenantIDForTest,
	})
	if err != nil {
		t.Fatalf("NewTenantInfoMetric() error = %v", err)
	}
	tenantInfoMetric.inventory.initialRetryInterval = time.Millisecond
	tenantInfoMetric.inventory.maxInitialRetryInterval = 2 * time.Millisecond
	tenantInfoMetric.Start(context.Background())

	select {
	case <-store.secondCall:
	case <-time.After(time.Second):
		t.Fatal("tenant inventory did not retry the failed initial refresh")
	}
	tenantInfoMetric.Shutdown()

	snapshot := tenantInfoMetric.inventory.snapshot()
	assertTenantInfoObservations(t, snapshot.observations, []string{"tenant-after-retry"})
	if snapshot.lastUpdated.IsZero() {
		t.Fatal("last successful refresh timestamp is zero after retry")
	}
}

func TestTenantInfoMetricShutdownCancelsRefresh(t *testing.T) {
	store := &blockingTenantLister{started: make(chan struct{})}
	meterProvider := sdkmetric.NewMeterProvider()
	tenantInfoMetric, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		Store:           store,
		Multitenant:     true,
		DefaultTenantID: defaultTenantIDForTest,
	})
	if err != nil {
		t.Fatalf("NewTenantInfoMetric() error = %v", err)
	}
	tenantInfoMetric.Start(context.Background())
	select {
	case <-store.started:
	case <-time.After(time.Second):
		t.Fatal("tenant inventory refresh did not start")
	}

	shutdownDone := make(chan struct{})
	go func() {
		tenantInfoMetric.Shutdown()
		close(shutdownDone)
	}()
	select {
	case <-shutdownDone:
	case <-time.After(time.Second):
		t.Fatal("Shutdown() did not cancel the tenant inventory refresh")
	}
}

func TestTenantInfoInventoryRefreshTimeoutCancelsStoreQuery(t *testing.T) {
	store := &blockingTenantLister{started: make(chan struct{})}
	inventory := &tenantInfoInventory{
		logger:          slogt.New(t),
		store:           store,
		defaultTenantID: defaultTenantIDForTest,
		refreshTimeout:  10 * time.Millisecond,
	}
	err := inventory.refresh(t.Context())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("refresh() error = %v, want context deadline exceeded", err)
	}
}

func TestTenantInfoMetricCollectionDoesNotQueryTenantStore(t *testing.T) {
	store := &recordingTenantLister{
		tenants: []*tenantstore.Tenant{
			newMetricTenant("tenant-a", "datacenter-a", "cloud-a", tenantstore.TenantStatusActive),
		},
	}
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	tenantInfoMetric, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		Store:           store,
		Multitenant:     true,
		DefaultTenantID: defaultTenantIDForTest,
	})
	if err != nil {
		t.Fatalf("NewTenantInfoMetric() error = %v", err)
	}
	if calls := store.callCount(); calls != 0 {
		t.Fatalf("tenant store calls during metric registration = %d, want 0", calls)
	}
	if refreshErr := tenantInfoMetric.inventory.refresh(t.Context()); refreshErr != nil {
		t.Fatalf("refresh() error = %v", refreshErr)
	}
	if calls := store.callCount(); calls != 1 {
		t.Fatalf("tenant store calls after initialization = %d, want 1", calls)
	}
	if timeout := store.queryTimeout(); timeout <= 0 || timeout > tenantInfoRefreshTimeout {
		t.Errorf("tenant store query timeout = %v, want a value from 0 through %v", timeout, tenantInfoRefreshTimeout)
	}

	store.setError(errors.New("database unavailable"))
	counter, err := meterProvider.Meter("tenant-info-test").Int64Counter("tenant_info_other_metric")
	if err != nil {
		t.Fatalf("Int64Counter() error = %v", err)
	}
	counter.Add(t.Context(), 1)

	var resourceMetrics metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &resourceMetrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	if calls := store.callCount(); calls != 1 {
		t.Errorf("tenant store calls after metric collection = %d, want 1", calls)
	}
	if !containsMetric(resourceMetrics, MetricTenantInfo) {
		t.Errorf("metric collection does not contain %s", MetricTenantInfo)
	}
	if !containsMetric(resourceMetrics, MetricTenantInfoLastUpdatedTimestamp) {
		t.Errorf("metric collection does not contain %s", MetricTenantInfoLastUpdatedTimestamp)
	}
	if !containsMetric(resourceMetrics, "tenant_info_other_metric") {
		t.Error("metric collection does not contain tenant_info_other_metric")
	}
}

func TestTenantInfoMetricCollectsOneInventorySnapshot(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	tenantInfoMetric, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		Store:           tenantstore.NewMockTenantStore(),
		Multitenant:     true,
		DefaultTenantID: defaultTenantIDForTest,
	})
	if err != nil {
		t.Fatalf("NewTenantInfoMetric() error = %v", err)
	}

	observationA := tenantInfoObservation{tenantID: "tenant-a", datacenter: "datacenter-a", csp: "cloud-a"}
	observationB := tenantInfoObservation{tenantID: "tenant-b", datacenter: "datacenter-b", csp: "cloud-b"}
	timeA := time.Unix(100, 0)
	timeB := time.Unix(200, 0)
	tenantInfoMetric.inventory.replace([]tenantInfoObservation{observationA}, timeA)

	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		for range 1000 {
			tenantInfoMetric.inventory.replace([]tenantInfoObservation{observationA}, timeA)
			tenantInfoMetric.inventory.replace([]tenantInfoObservation{observationB}, timeB)
		}
	}()

	for range 100 {
		tenantID, lastUpdated := collectTenantInfoSnapshot(t, reader)
		switch tenantID {
		case observationA.tenantID:
			if lastUpdated != float64(timeA.Unix()) {
				t.Errorf("tenant %q timestamp = %v, want %v", tenantID, lastUpdated, timeA.Unix())
			}
		case observationB.tenantID:
			if lastUpdated != float64(timeB.Unix()) {
				t.Errorf("tenant %q timestamp = %v, want %v", tenantID, lastUpdated, timeB.Unix())
			}
		default:
			t.Errorf("unexpected tenant %q", tenantID)
		}
	}
	<-writeDone
}

func TestTenantInfoInventoryRefreshKeepsLastSuccessfulInventory(t *testing.T) {
	store := &recordingTenantLister{
		tenants: []*tenantstore.Tenant{
			newMetricTenant("tenant-a", "datacenter-a", "cloud-a", tenantstore.TenantStatusActive),
		},
	}
	inventory := &tenantInfoInventory{
		logger:          slogt.New(t),
		store:           store,
		defaultTenantID: defaultTenantIDForTest,
		refreshTimeout:  tenantInfoRefreshTimeout,
	}
	if err := inventory.refresh(t.Context()); err != nil {
		t.Fatalf("initial refresh() error = %v", err)
	}

	store.setTenants([]*tenantstore.Tenant{
		newMetricTenant("tenant-b", "datacenter-b", "cloud-b", tenantstore.TenantStatusActive),
	})
	if err := inventory.refresh(t.Context()); err != nil {
		t.Fatalf("second refresh() error = %v", err)
	}
	snapshot := inventory.snapshot()
	assertTenantInfoObservations(t, snapshot.observations, []string{"tenant-b"})
	if snapshot.lastUpdated.IsZero() {
		t.Fatal("last successful refresh timestamp is zero")
	}

	store.setError(errors.New("database unavailable"))
	if err := inventory.refresh(t.Context()); err == nil {
		t.Fatal("refresh() with tenant store error returned nil error")
	}
	gotSnapshot := inventory.snapshot()
	assertTenantInfoObservations(t, gotSnapshot.observations, []string{"tenant-b"})
	if !gotSnapshot.lastUpdated.Equal(snapshot.lastUpdated) {
		t.Errorf("last successful refresh timestamp = %v, want %v", gotSnapshot.lastUpdated, snapshot.lastUpdated)
	}
}

func TestTenantInfoMetricDoesNotReportSingleTenantSeriesForEmptyMultitenantInventory(t *testing.T) {
	store := tenantstore.NewMockTenantStore()
	defaultTenantUUID := uuid.New()
	store.Tenants[defaultTenantUUID] = &tenantstore.Tenant{
		UUID:   defaultTenantUUID,
		ID:     stringPointer(defaultTenantIDForTest),
		Status: tenantstore.TenantStatusActive,
	}

	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	tenantInfoMetric, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		Store:           store,
		Multitenant:     true,
		DefaultTenantID: defaultTenantIDForTest,
	})
	if err != nil {
		t.Fatalf("NewTenantInfoMetric() error = %v", err)
	}
	if refreshErr := tenantInfoMetric.inventory.refresh(t.Context()); refreshErr != nil {
		t.Fatalf("refresh() error = %v", refreshErr)
	}

	points := collectTenantInfoPoints(t, reader)
	if len(points) != 0 {
		t.Fatalf("tenant info points = %d, want 0", len(points))
	}
}

func TestTenantInfoMetricSkipsInvalidTenants(t *testing.T) {
	store := tenantstore.NewMockTenantStore()
	valid := newMetricTenant("valid-tenant", "valid-datacenter", "valid-cloud", tenantstore.TenantStatusActive)
	missingID := newMetricTenant("", "missing-id-datacenter", "missing-id-cloud", tenantstore.TenantStatusActive)
	missingDatacenter := newMetricTenant("missing-datacenter", "", "missing-datacenter-cloud", tenantstore.TenantStatusActive)
	store.Tenants[valid.UUID] = valid
	store.Tenants[missingID.UUID] = missingID
	store.Tenants[missingDatacenter.UUID] = missingDatacenter

	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	tenantInfoMetric, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		Store:           store,
		Multitenant:     true,
		DefaultTenantID: defaultTenantIDForTest,
	})
	if err != nil {
		t.Fatalf("NewTenantInfoMetric() error = %v", err)
	}
	if refreshErr := tenantInfoMetric.inventory.refresh(t.Context()); refreshErr != nil {
		t.Fatalf("refresh() error = %v", refreshErr)
	}

	points := collectTenantInfoPoints(t, reader)
	assertTenantInfoInventory(t, points, map[string]map[string]string{
		"valid-tenant": {
			"tenant":          "valid-tenant",
			"datacenter_name": "valid-datacenter",
			"csp":             "valid-cloud",
		},
	})
}

func TestTenantInfoMetricRejectsMissingDependencies(t *testing.T) {
	meterProvider := sdkmetric.NewMeterProvider()
	if _, err := NewTenantInfoMetric(nil, TenantInfoMetricConfig{}); err == nil {
		t.Error("NewTenantInfoMetric() with nil meter provider returned nil error")
	}
	if _, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{}); err == nil {
		t.Error("NewTenantInfoMetric() with nil logger returned nil error")
	}
	if _, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger: slogt.New(t),
	}); err == nil {
		t.Error("NewTenantInfoMetric() with empty default tenant ID returned nil error")
	}
	if _, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		Multitenant:     true,
		DefaultTenantID: defaultTenantIDForTest,
	}); err == nil {
		t.Error("NewTenantInfoMetric() with nil multitenant store returned nil error")
	}
	if _, err := NewTenantInfoMetric(meterProvider, TenantInfoMetricConfig{
		Logger:          slogt.New(t),
		DefaultTenantID: defaultTenantIDForTest,
	}); err == nil {
		t.Error("NewTenantInfoMetric() with empty single-tenant datacenter returned nil error")
	}
}

func newMetricTenant(id, datacenter, csp string, status tenantstore.TenantStatus) *tenantstore.Tenant {
	return &tenantstore.Tenant{
		UUID:        uuid.New(),
		ID:          stringPointer(id),
		ClusterName: stringPointer(datacenter),
		CSP:         stringPointer(csp),
		Status:      status,
	}
}

func collectTenantInfoPoints(t *testing.T, reader *sdkmetric.ManualReader) []metricdata.DataPoint[int64] {
	t.Helper()
	var resourceMetrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &resourceMetrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	for _, scopeMetrics := range resourceMetrics.ScopeMetrics {
		for _, collectedMetric := range scopeMetrics.Metrics {
			if collectedMetric.Name != MetricTenantInfo {
				continue
			}
			gauge, ok := collectedMetric.Data.(metricdata.Gauge[int64])
			if !ok {
				t.Fatalf("%s data type = %T, want metricdata.Gauge[int64]", MetricTenantInfo, collectedMetric.Data)
			}
			return gauge.DataPoints
		}
	}
	return nil
}

func collectTenantInfoSnapshot(t *testing.T, reader *sdkmetric.ManualReader) (string, float64) {
	t.Helper()
	var resourceMetrics metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &resourceMetrics); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var tenantID string
	var lastUpdated float64
	for _, scopeMetrics := range resourceMetrics.ScopeMetrics {
		for _, collectedMetric := range scopeMetrics.Metrics {
			switch collectedMetric.Name {
			case MetricTenantInfo:
				gauge, ok := collectedMetric.Data.(metricdata.Gauge[int64])
				if !ok || len(gauge.DataPoints) != 1 {
					t.Fatalf("%s data = %T with %d points, want one metricdata.Gauge[int64] point", MetricTenantInfo, collectedMetric.Data, len(gauge.DataPoints))
				}
				tenantID = pointAttributes(gauge.DataPoints[0])["tenant"]
			case MetricTenantInfoLastUpdatedTimestamp:
				gauge, ok := collectedMetric.Data.(metricdata.Gauge[float64])
				if !ok || len(gauge.DataPoints) != 1 {
					t.Fatalf("%s data = %T with %d points, want one metricdata.Gauge[float64] point", MetricTenantInfoLastUpdatedTimestamp, collectedMetric.Data, len(gauge.DataPoints))
				}
				lastUpdated = gauge.DataPoints[0].Value
			}
		}
	}
	return tenantID, lastUpdated
}

func assertTenantInfoInventory(t *testing.T, points []metricdata.DataPoint[int64], want map[string]map[string]string) {
	t.Helper()
	if len(points) != len(want) {
		t.Fatalf("tenant info points = %d, want %d", len(points), len(want))
	}
	for _, point := range points {
		attributes := pointAttributes(point)
		tenantID := attributes["tenant"]
		wantAttributes, ok := want[tenantID]
		if !ok {
			t.Errorf("unexpected tenant info point %v", attributes)
			continue
		}
		assertTenantInfoPoint(t, point, wantAttributes)
	}
}

func assertTenantInfoPoint(t *testing.T, point metricdata.DataPoint[int64], want map[string]string) {
	t.Helper()
	if point.Value != 1 {
		t.Errorf("tenant info value = %d, want 1", point.Value)
	}
	got := pointAttributes(point)
	for name, wantValue := range want {
		if got[name] != wantValue {
			t.Errorf("tenant info attribute %q = %q, want %q", name, got[name], wantValue)
		}
	}
}

func pointAttributes(point metricdata.DataPoint[int64]) map[string]string {
	attributes := make(map[string]string)
	for _, attr := range point.Attributes.ToSlice() {
		attributes[string(attr.Key)] = attr.Value.AsString()
	}
	return attributes
}

func assertTenantInfoObservations(t *testing.T, observations []tenantInfoObservation, wantTenantIDs []string) {
	t.Helper()
	if len(observations) != len(wantTenantIDs) {
		t.Fatalf("tenant info observations = %d, want %d", len(observations), len(wantTenantIDs))
	}
	for index, wantTenantID := range wantTenantIDs {
		if observations[index].tenantID != wantTenantID {
			t.Errorf("tenant info observation %d tenant ID = %q, want %q", index, observations[index].tenantID, wantTenantID)
		}
	}
}

func containsMetric(resourceMetrics metricdata.ResourceMetrics, name string) bool {
	for _, scopeMetrics := range resourceMetrics.ScopeMetrics {
		for _, collectedMetric := range scopeMetrics.Metrics {
			if collectedMetric.Name == name {
				return true
			}
		}
	}
	return false
}

type recordingTenantLister struct {
	mu              sync.Mutex
	tenants         []*tenantstore.Tenant
	err             error
	calls           int
	observedTimeout time.Duration
	called          chan struct{}
}

func (s *recordingTenantLister) List(ctx context.Context, _ *tenantstore.TenantFilter) ([]*tenantstore.Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if deadline, ok := ctx.Deadline(); ok {
		s.observedTimeout = time.Until(deadline)
	}
	if s.called != nil {
		select {
		case s.called <- struct{}{}:
		default:
		}
	}
	return append([]*tenantstore.Tenant(nil), s.tenants...), s.err
}

func (s *recordingTenantLister) setTenants(tenants []*tenantstore.Tenant) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tenants = tenants
	s.err = nil
}

func (s *recordingTenantLister) setError(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *recordingTenantLister) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *recordingTenantLister) queryTimeout() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.observedTimeout
}

type blockingTenantLister struct {
	started chan struct{}
	once    sync.Once
}

type retryTenantLister struct {
	mu         sync.Mutex
	tenant     *tenantstore.Tenant
	calls      int
	secondCall chan struct{}
	once       sync.Once
}

func (s *retryTenantLister) List(context.Context, *tenantstore.TenantFilter) ([]*tenantstore.Tenant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls == 1 {
		return nil, errors.New("initial database failure")
	}
	s.once.Do(func() {
		close(s.secondCall)
	})
	return []*tenantstore.Tenant{s.tenant}, nil
}

func (s *blockingTenantLister) List(ctx context.Context, _ *tenantstore.TenantFilter) ([]*tenantstore.Tenant, error) {
	s.once.Do(func() {
		close(s.started)
	})
	<-ctx.Done()
	return nil, ctx.Err()
}

func stringPointer(value string) *string {
	return &value
}
