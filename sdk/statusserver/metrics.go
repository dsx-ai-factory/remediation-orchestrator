// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package statusserver

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const statusCheckFailuresMetricName = "maestro_status_check_failures_total"

var (
	statusCheckFailuresCounter metric.Int64Counter
	statusCheckFailuresOnce    sync.Once
	statusCheckFailuresInitErr error
)

func statusCheckFailures() (metric.Int64Counter, error) {
	statusCheckFailuresOnce.Do(func() {
		meter := otel.GetMeterProvider().Meter("maestro-statusserver")
		statusCheckFailuresCounter, statusCheckFailuresInitErr = meter.Int64Counter(
			statusCheckFailuresMetricName,
			metric.WithDescription("Failures of individual /status health checks, partitioned by check name."),
		)
	})
	return statusCheckFailuresCounter, statusCheckFailuresInitErr
}

func recordCheckFailure(ctx context.Context, check string) {
	counter, err := statusCheckFailures()
	if err != nil || counter == nil {
		return
	}
	counter.Add(ctx, 1, metric.WithAttributes(attribute.String("check", check)))
}
