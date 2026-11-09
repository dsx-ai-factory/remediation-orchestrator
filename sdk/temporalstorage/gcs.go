// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalstorage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"cloud.google.com/go/storage"
	"go.temporal.io/sdk/contrib/aws/s3driver"
	"go.temporal.io/sdk/converter"
	"google.golang.org/api/googleapi"
)

// Persisted in Temporal references; keep this stable across releases.
const gcsDriverName = "gcs"

// Reuse Temporal's serialization, content-addressed keys and SHA-256 checks,
// replacing its object client with native GCS calls. No S3 API or HMAC keys are used.
type gcsDriver struct {
	converter.StorageDriver
}

func (*gcsDriver) Type() string { return gcsDriverName }

func newGCSDriver(ctx context.Context, c GCSConfig, maxPayloadSize int) (converter.StorageDriver, error) {
	// Shared for the process lifetime, using ADC (including GKE Workload Identity).
	client, err := storage.NewClient(ctx, storage.WithJSONReads())
	if err != nil {
		return nil, fmt.Errorf("create GCS client: %w", err)
	}
	driver, err := s3driver.NewDriver(s3driver.Options{
		Client:     &gcsObjectClient{client: client, maxPayloadSize: maxPayloadSize},
		Bucket:     s3driver.StaticBucket(c.Bucket),
		DriverName: gcsDriverName, MaxPayloadSize: maxPayloadSize,
	})
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	return &gcsDriver{StorageDriver: driver}, nil
}

type gcsObjectClient struct {
	client         *storage.Client
	maxPayloadSize int
}

var _ s3driver.Client = (*gcsObjectClient)(nil)

func (c *gcsObjectClient) PutObject(ctx context.Context, bucket, key string, data []byte) error {
	// Content-addressed objects are immutable. A concurrent writer of the same
	// payload may win this condition; neither writer needs object-delete permission.
	writer := c.client.Bucket(bucket).Object(key).If(storage.Conditions{DoesNotExist: true}).NewWriter(ctx)
	// Bound each upload's retry buffer instead of allocating the default 16 MiB.
	writer.ChunkSize = 1024 * 1024
	_, err := writer.Write(data)
	closeErr := writer.Close()
	if err == nil {
		err = closeErr
	}
	var apiErr *googleapi.Error
	// A 412 means the object already exists; another writer may have stored the
	// same payload at this content-addressed key, so treat it as success.
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusPreconditionFailed {
		return nil
	}
	return err
}

func (c *gcsObjectClient) ObjectExists(ctx context.Context, bucket, key string) (bool, error) {
	_, err := c.client.Bucket(bucket).Object(key).Attrs(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (c *gcsObjectClient) GetObject(ctx context.Context, bucket, key string) ([]byte, error) {
	reader, err := c.client.Bucket(bucket).Object(key).NewReader(ctx)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	limit := int64(c.maxPayloadSize)
	// Read one extra byte to distinguish an oversized object
	// from one that is exactly at the limit.
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("GCS object exceeds maximum payload size of %d bytes", limit)
	}
	return data, nil
}

func (*gcsObjectClient) Describe() map[string]string { return nil }
