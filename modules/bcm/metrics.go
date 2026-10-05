// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package bcm

import (
	"go.temporal.io/sdk/workflow"
)

const (
	metricDuplicateVendorTagCount = "maestro_bcm_duplicate_vendor_tag_count"
)

type metrics struct {
	tags map[string]string
}

func newMetrics(datacenter, clusterID string) *metrics {
	tags := map[string]string{
		"datacenter_name": datacenter,
		"cluster_id":      clusterID,
	}

	return &metrics{
		tags: tags,
	}
}

// RecordDuplicateVendorTagCountFromWorkflow records the exact number of duplicate vendor tags (serials) detected.
// This value is overwritten each time the metric is recorded.
// Only vendor tags with sync_status = 'current' are counted as duplicates.
//
// To investigate duplicates, check workflow logs for "duplicate vendor tag (serial) detected" warnings or run the query below against the node inventory.
//
//	SELECT datacenter_node_id, ARRAY_AGG(DISTINCT hostname) AS hostnames,
//	       ARRAY_AGG(DISTINCT cluster_id) AS clusters
//	FROM datacenter_nodes
//	WHERE last_synced_at > now() - INTERVAL '1 day'
//	  AND sync_status = 'current'
//	GROUP BY datacenter_node_id
//	HAVING COUNT(DISTINCT cluster_id) > 1 OR COUNT(DISTINCT hostname) > 1
//	ORDER BY datacenter_node_id;
func (m *metrics) RecordDuplicateVendorTagCountFromWorkflow(ctx workflow.Context, count int64) {
	if m == nil || workflow.IsReplaying(ctx) {
		return
	}

	metricsHandler := workflow.GetMetricsHandler(ctx)
	if len(m.tags) > 0 {
		metricsHandler = metricsHandler.WithTags(m.tags)
	}
	metricsHandler.Gauge(metricDuplicateVendorTagCount).Update(float64(count))
}
