// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalstorage

import (
	"context"
	"fmt"
	"net/url"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/aws/s3driver"
	"go.temporal.io/sdk/contrib/aws/s3driver/awssdkv2"
	"go.temporal.io/sdk/converter"
)

// Modes control reading stored payloads and offloading new payloads.
const (
	// ModeDisabled disables external storage without loading cloud credentials.
	ModeDisabled = "disabled"
	// ModeReadOnly resolves existing references without offloading new payloads.
	ModeReadOnly = "read-only"
	// ModeReadWrite resolves references and offloads payloads above the threshold.
	ModeReadWrite = "read-write"
)

const (
	BackendS3  = "s3"
	BackendGCS = "gcs"
)

// Config controls process-wide Temporal payload storage. Credentials come from
// the selected backend's default credential chain, separately from these settings.
type Config struct {
	Mode                      string
	Backend                   string
	PayloadSizeThresholdBytes int
	MaxPayloadSizeBytes       int
	S3                        S3Config
	GCS                       GCSConfig
}

// S3Config selects the bucket and optional S3-compatible service endpoint.
type S3Config struct {
	Bucket       string
	Region       string
	Endpoint     string
	UsePathStyle bool
}

// GCSConfig selects a bucket accessed through Google Application Default Credentials.
type GCSConfig struct {
	Bucket string
}

// Validate rejects unsafe or ambiguous storage configuration before dialing Temporal.
func (c Config) Validate() error {
	if c.Mode == ModeDisabled {
		return nil
	}
	if c.Mode != ModeReadOnly && c.Mode != ModeReadWrite {
		return fmt.Errorf("mode must be disabled, read-only, or read-write")
	}
	if c.PayloadSizeThresholdBytes <= 0 || c.MaxPayloadSizeBytes < c.PayloadSizeThresholdBytes {
		return fmt.Errorf("payload sizes must be positive and the maximum payload size must be at least the offloading threshold")
	}
	switch c.Backend {
	case BackendS3:
		return c.S3.Validate()
	case "", BackendGCS:
		return c.GCS.Validate()
	default:
		return fmt.Errorf("backend must be s3 or gcs")
	}
}

// Validate checks the S3 destination without making network requests.
func (c S3Config) Validate() error {
	if c.Bucket == "" || c.Region == "" {
		return fmt.Errorf("S3 bucket and region are required")
	}
	if c.Endpoint != "" {
		u, err := url.Parse(c.Endpoint)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("S3 endpoint must be an HTTP(S) URL without credentials, query, or fragment")
		}
	}
	return nil
}

// Validate checks the GCS destination without making network requests.
func (c GCSConfig) Validate() error {
	if c.Bucket == "" {
		return fmt.Errorf("GCS bucket is required")
	}
	return nil
}

// DefaultConfig leaves offloading disabled until explicitly enabled at startup.
func DefaultConfig() Config {
	// Offload at 1.8 MB after compression; maximum payload size is 50 MiB (~52.43 MB).
	return Config{Mode: ModeDisabled, Backend: BackendGCS, PayloadSizeThresholdBytes: 1_800_000, MaxPayloadSizeBytes: 50 * 1024 * 1024}
}

// New validates startup settings and constructs the native Temporal storage driver.
// Disabled mode returns nil without loading cloud credentials.
func New(ctx context.Context, c Config) (*converter.ExternalStorage, error) {
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Temporal external storage config: %w", err)
	}
	if c.Mode == ModeDisabled {
		return nil, nil
	}
	var driver converter.StorageDriver
	var err error
	bucket := c.GCS.Bucket
	if c.Backend == BackendS3 {
		bucket = c.S3.Bucket
		driver, err = newS3Driver(ctx, c.S3, c.MaxPayloadSizeBytes)
	} else {
		driver, err = newGCSDriver(ctx, c.GCS, c.MaxPayloadSizeBytes)
	}
	if err != nil {
		return nil, fmt.Errorf("create Temporal storage driver: %w", err)
	}
	meteredStorageDriver, err := newMeteredStorageDriver(driver, bucket)
	if err != nil {
		return nil, err
	}
	storage := &converter.ExternalStorage{Drivers: []converter.StorageDriver{meteredStorageDriver}, PayloadSizeThreshold: c.PayloadSizeThresholdBytes}
	if c.Mode == ModeReadOnly {
		storage.DriverSelector = readOnlySelector{}
	}
	return storage, nil
}

func newS3Driver(ctx context.Context, c S3Config, maxPayloadSize int) (converter.StorageDriver, error) {
	awsConfig, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(c.Region))
	if err != nil {
		return nil, fmt.Errorf("load Temporal storage AWS configuration: %w", err)
	}
	s3Client := s3.NewFromConfig(awsConfig, func(o *s3.Options) {
		o.UsePathStyle = c.UsePathStyle
		if c.Endpoint != "" {
			o.BaseEndpoint = &c.Endpoint
		}
	})
	return s3driver.NewDriver(s3driver.Options{
		Client: awssdkv2.NewClient(s3Client), Bucket: s3driver.StaticBucket(c.Bucket), MaxPayloadSize: maxPayloadSize,
	})
}

type readOnlySelector struct{}

func (readOnlySelector) SelectDriver(converter.StorageDriverSelectContext, *commonpb.Payload) (converter.StorageDriver, error) {
	return nil, nil
}

// ConfigureClient enables native SDK storage. Application history readers use GetWorkflowHistory.
// Workers inherit storage from the client passed to worker.New.
func ConfigureClient(options *client.Options, storage *converter.ExternalStorage) {
	if storage == nil {
		return
	}
	options.ExternalStorage = *storage
}
