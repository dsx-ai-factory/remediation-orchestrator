// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"fmt"
	"math"
	"time"
)

// sigmaK is the standard I-chart control-limit multiplier. Three sigma is
// the SPC convention for "out of statistical control"; configurable k
// would invite per-deployment drift and is intentionally not exposed.
const sigmaK = 3.0

// ThresholdGenerator computes SPC I-chart control limits over the active
// metric aggregates and writes them as the active threshold set.
type ThresholdGenerator struct {
	store      *Store
	minSamples int
}

// NewThresholdGenerator returns a generator that reads aggregates with
// at least minSamples observations per group.
func NewThresholdGenerator(store *Store, minSamples int) *ThresholdGenerator {
	return &ThresholdGenerator{store: store, minSamples: minSamples}
}

// Generate computes thresholds from the current metric aggregates and
// makes them the active set. Returns the number of thresholds written.
// generatedBy and expiresAt are written verbatim to every row.
func (g *ThresholdGenerator) Generate(ctx context.Context, generatedBy string, expiresAt *time.Time) (int, error) {
	aggregates, err := g.store.GetMetricAggregates(ctx, g.minSamples)
	if err != nil {
		return 0, fmt.Errorf("fetch metric aggregates: %w", err)
	}
	if len(aggregates) == 0 {
		return 0, nil
	}

	now := time.Now().UTC()
	thresholds := make([]*DynamicThreshold, 0, len(aggregates))
	for _, a := range aggregates {
		// Defense-in-depth: GetMetricAggregates excludes stddev<=0/NULL, but a
		// future change to its HAVING clause shouldn't push non-finite values
		// into SetActiveThresholds (which would reject the whole batch).
		if math.IsNaN(a.Mean) || math.IsInf(a.Mean, 0) || math.IsNaN(a.StdDev) || math.IsInf(a.StdDev, 0) {
			continue
		}
		count := int(a.SampleCount)
		lo, hi := computeControlLimits(a.Mean, a.StdDev, sigmaK)

		thresholds = append(thresholds, &DynamicThreshold{
			TestName:       a.TestName,
			MetricName:     a.MetricName,
			HardwareConfig: a.HardwareConfig,
			SoftwareConfig: a.SoftwareConfig,
			ThresholdMin:   &lo,
			ThresholdMax:   &hi,
			Unit:           a.Unit,
			SampleCount:    &count,
			SampleMean:     &a.Mean,
			SampleStdDev:   &a.StdDev,
			Active:         true,
			GeneratedAt:    now,
			ExpiresAt:      expiresAt,
			CreatedBy:      generatedBy,
		})
	}
	if len(thresholds) == 0 {
		return 0, nil
	}
	if err = g.store.SetActiveThresholds(ctx, thresholds); err != nil {
		return 0, fmt.Errorf("set active thresholds: %w", err)
	}
	return len(thresholds), nil
}

// computeControlLimits applies the SPC I-chart formula: mean ± k·σ.
func computeControlLimits(mean, stddev, k float64) (min, max float64) {
	delta := k * stddev
	return mean - delta, mean + delta
}
