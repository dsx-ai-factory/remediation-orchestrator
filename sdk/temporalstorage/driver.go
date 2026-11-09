// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalstorage

import (
	"fmt"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/proto"
)

const (
	// Metric attribute names.
	operationAttribute = "operation"
	outcomeAttribute   = "outcome"

	// Storage operations reported in metrics.
	operationStore    = "store"
	operationRetrieve = "retrieve"

	// Operation outcomes reported in metrics.
	outcomeSuccess = "success"
	outcomeError   = "error"

	// Fields in Temporal external-storage claims.
	claimBucketKey = "bucket"
)

// A reference contains its own bucket name. Restrict reads even when the cloud
// identity can access other buckets, particularly for caller-supplied UI input.
type storageDriver struct {
	converter.StorageDriver
	bucket                  string
	operationsCountMetric   metric.Int64Counter
	bytesCountMetric        metric.Int64Counter
	durationHistogramMetric metric.Float64Histogram
}

func newMeteredStorageDriver(driver converter.StorageDriver, bucket string) (*storageDriver, error) {
	meter := otel.Meter("maestro-temporal-storage")
	operations, err := meter.Int64Counter("maestro_temporal_external_storage_operations_total",
		metric.WithDescription("External payload storage calls by operation and outcome"))
	if err != nil {
		return nil, fmt.Errorf("create storage operations metric: %w", err)
	}
	bytes, err := meter.Int64Counter("maestro_temporal_external_storage_payload_bytes_total",
		metric.WithDescription("Serialized payload bytes successfully stored or retrieved; not bucket occupancy"), metric.WithUnit("By"))
	if err != nil {
		return nil, fmt.Errorf("create storage bytes metric: %w", err)
	}
	duration, err := meter.Float64Histogram("maestro_temporal_external_storage_duration_seconds",
		metric.WithDescription("External payload storage call duration including failures"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.1, 1, 5, 10, 30, 60))
	if err != nil {
		return nil, fmt.Errorf("create storage duration metric: %w", err)
	}
	return &storageDriver{StorageDriver: driver, bucket: bucket, operationsCountMetric: operations, bytesCountMetric: bytes, durationHistogramMetric: duration}, nil
}

func (d *storageDriver) Store(ctx converter.StorageDriverStoreContext, payloads []*commonpb.Payload) (claims []converter.StorageDriverClaim, err error) {
	start := time.Now()
	defer func() {
		outcome := outcomeSuccess
		if err != nil {
			outcome = outcomeError
		}
		attrs := metric.WithAttributes(attribute.String(operationAttribute, operationStore), attribute.String(outcomeAttribute, outcome))
		d.operationsCountMetric.Add(ctx.Context, 1, attrs)
		d.durationHistogramMetric.Record(ctx.Context, time.Since(start).Seconds(), attrs)
		if err == nil {
			for _, p := range payloads {
				d.bytesCountMetric.Add(ctx.Context, int64(proto.Size(p)), metric.WithAttributes(attribute.String(operationAttribute, operationStore)))
			}
		}
	}()
	return d.StorageDriver.Store(ctx, payloads)
}

func (d *storageDriver) Retrieve(ctx converter.StorageDriverRetrieveContext, claims []converter.StorageDriverClaim) (payloads []*commonpb.Payload, err error) {
	start := time.Now()
	defer func() {
		outcome := outcomeSuccess
		if err != nil {
			outcome = outcomeError
		}
		attrs := metric.WithAttributes(attribute.String(operationAttribute, operationRetrieve), attribute.String(outcomeAttribute, outcome))
		d.operationsCountMetric.Add(ctx.Context, 1, attrs)
		d.durationHistogramMetric.Record(ctx.Context, time.Since(start).Seconds(), attrs)
		if err == nil {
			for _, p := range payloads {
				d.bytesCountMetric.Add(ctx.Context, int64(proto.Size(p)), metric.WithAttributes(attribute.String(operationAttribute, operationRetrieve)))
			}
		}
	}()
	for _, claim := range claims {
		if claim.ClaimData[claimBucketKey] != d.bucket {
			return nil, fmt.Errorf("external payload references a bucket outside this deployment's storage configuration")
		}
	}
	return d.StorageDriver.Retrieve(ctx, claims)
}
