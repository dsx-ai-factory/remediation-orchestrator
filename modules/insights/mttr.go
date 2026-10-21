// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// MTTRBucket aggregates the mean time-to-repair across fully-automated
// breakfix cycles whose ExitTime fell into a fixed-width bucket starting
// at BucketStart.
//
// "Fully automated" means engineer/operator/provider were never involved
// in the cycle — i.e. BreakFixEffectiveness.Success is true. This matches
// the Grafana formula:
//
//	sum(increase(maestro_breakfix_automation_duration_seconds_sum{
//	    engineer_involved="false",
//	    operator_involved="false",
//	    provider_involved="false",
//	}[range]))
//	/ sum(increase(maestro_breakfix_automation_duration_seconds_count{...}[range]))
//
// MeanSeconds is null (omitted from JSON via the pointer) when the bucket
// contains zero fully-automated repairs, so the chart can render a gap
// rather than misleadingly plotting zero.
type MTTRBucket struct {
	BucketStart time.Time `json:"bucket_start"`
	MeanSeconds *float64  `json:"mean_seconds,omitempty"`
	RepairCount int       `json:"repair_count"`
}

// mttrPercentile returns the p-th percentile (0–1) of the successful repair
// durations in records, or nil when there are no successful repairs.
func mttrPercentile(records []*BreakFixEffectiveness, p float64) *float64 {
	var durations []float64
	for _, r := range records {
		if r.Success {
			durations = append(durations, r.RemediationDuration.Seconds())
		}
	}
	if len(durations) == 0 {
		return nil
	}
	sort.Float64s(durations)
	idx := int(p * float64(len(durations)))
	if idx >= len(durations) {
		idx = len(durations) - 1
	}
	v := durations[idx]
	return &v
}

func (mod *Module) calculateMTTRTimeSeries(
	ctx context.Context,
	from time.Time,
	to time.Time,
	bucketSize time.Duration,
) ([]MTTRBucket, *float64, error) {
	if bucketSize <= 0 {
		return nil, nil, fmt.Errorf("bucketSize must be positive, got %v", bucketSize)
	}

	_, records, err := calculateBreakFixEffectiveness(ctx, from, to, mod.historyModule, mod.logger)
	if err != nil {
		return nil, nil, err
	}

	p95 := mttrPercentile(records, 0.95)

	bucketStart := from.UTC().Truncate(bucketSize)
	endUTC := to.UTC()
	type accum struct {
		totalSeconds float64
		count        int
	}
	accums := make([]accum, 0)
	for t := bucketStart; t.Before(endUTC); t = t.Add(bucketSize) {
		accums = append(accums, accum{})
	}
	if len(accums) == 0 {
		return []MTTRBucket{}, p95, nil
	}

	for _, r := range records {
		if !r.Success {
			continue
		}
		idx := int(r.ExitTime.Sub(bucketStart) / bucketSize)
		if idx < 0 || idx >= len(accums) {
			continue
		}
		accums[idx].totalSeconds += r.RemediationDuration.Seconds()
		accums[idx].count++
	}

	buckets := make([]MTTRBucket, len(accums))
	for i, a := range accums {
		buckets[i] = MTTRBucket{
			BucketStart: bucketStart.Add(time.Duration(i) * bucketSize),
			RepairCount: a.count,
		}
		if a.count > 0 {
			mean := a.totalSeconds / float64(a.count)
			buckets[i].MeanSeconds = &mean
		}
	}
	return buckets, p95, nil
}
