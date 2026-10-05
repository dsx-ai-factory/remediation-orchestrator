// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package noderegistry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestListNodesClusterIDFilterTelemetry pins the exact function-label strings and
// the empty/set classification for list_nodes' two filter args; a typo would
// silently break the Track A gate. The shared counter/trace mechanics are covered
// by the slurm.get_nodes tests.
func TestListNodesClusterIDFilterTelemetry(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	original := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(original) })

	n := &Module{}
	n.recordListNodesClusterIDFilterUsage("", nil)
	n.recordListNodesClusterIDFilterUsage("c1", nil)
	n.recordListNodesClusterIDFilterUsage("", []string{"a", "b"})
	n.recordListNodesClusterIDFilterUsage("c1", []string{"a"})

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}

	points := findClusterIDUsagePoints(t, rm)

	// 2 set + 2 empty for cluster_id_filter; 2 empty + 2 set for exact_cluster_ids_filter.
	want := map[[2]string]int64{
		{"noderegistry.list_nodes.cluster_id_filter", "set"}:          2,
		{"noderegistry.list_nodes.cluster_id_filter", "empty"}:        2,
		{"noderegistry.list_nodes.exact_cluster_ids_filter", "set"}:   2,
		{"noderegistry.list_nodes.exact_cluster_ids_filter", "empty"}: 2,
	}
	got := map[[2]string]int64{}
	for _, dp := range points {
		fn, _ := dp.Attributes.Value("function")
		st, _ := dp.Attributes.Value("state")
		got[[2]string{fn.AsString(), st.AsString()}] = dp.Value
	}
	for key, count := range want {
		if got[key] != count {
			t.Errorf("function=%q state=%q: got %d, want %d", key[0], key[1], got[key], count)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("unexpected label combination function=%q state=%q (count=%d)", key[0], key[1], got[key])
		}
	}
}

func findClusterIDUsagePoints(t *testing.T, rm metricdata.ResourceMetrics) []metricdata.DataPoint[int64] {
	t.Helper()
	const name = "maestro_cluster_id_usage_total"
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("expected Sum[int64] for %s, got %T", name, m.Data)
			}
			return sum.DataPoints
		}
	}
	t.Fatalf("metric %s not found", name)
	return nil
}
