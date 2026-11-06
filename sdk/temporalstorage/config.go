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

// Modes control reading stored payloads from S3 and offloading new payloads to it.
const (
	// ModeDisabled disables external storage without loading AWS configuration.
	ModeDisabled = "disabled"
	// ModeReadOnly resolves existing references without offloading new payloads.
	ModeReadOnly = "read-only"
	// ModeReadWrite resolves references and offloads payloads above the threshold.
	ModeReadWrite = "read-write"
)

// Config controls process-wide Temporal payload storage. Credentials come from
// the standard AWS credential chain, separately from these settings.
type Config struct {
	Mode                      string
	PayloadSizeThresholdBytes int
	MaxPayloadSizeBytes       int
	S3                        S3Config
}

// S3Config selects the bucket and optional S3-compatible service endpoint.
type S3Config struct {
	Bucket       string
	Region       string
	Endpoint     string
	UsePathStyle bool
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
	return c.S3.Validate()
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

// DefaultConfig leaves offloading disabled until explicitly enabled at startup.
func DefaultConfig() Config {
	// Offload at 1.8 MB after compression; maximum payload size is 50 MiB (~52.43 MB).
	return Config{Mode: ModeDisabled, PayloadSizeThresholdBytes: 1_800_000, MaxPayloadSizeBytes: 50 * 1024 * 1024}
}

// New validates startup settings and constructs the native Temporal storage driver.
// Disabled mode returns nil without loading AWS configuration.
func New(ctx context.Context, c Config) (*converter.ExternalStorage, error) {
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Temporal external storage config: %w", err)
	}
	if c.Mode == ModeDisabled {
		return nil, nil
	}
	awsConfig, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(c.S3.Region))
	if err != nil {
		return nil, fmt.Errorf("load Temporal storage AWS configuration: %w", err)
	}
	s3Client := s3.NewFromConfig(awsConfig, func(o *s3.Options) {
		o.UsePathStyle = c.S3.UsePathStyle
		if c.S3.Endpoint != "" {
			o.BaseEndpoint = &c.S3.Endpoint
		}
	})
	driver, err := s3driver.NewDriver(s3driver.Options{
		Client: awssdkv2.NewClient(s3Client), Bucket: s3driver.StaticBucket(c.S3.Bucket), MaxPayloadSize: c.MaxPayloadSizeBytes,
	})
	if err != nil {
		return nil, fmt.Errorf("create Temporal S3 storage driver: %w", err)
	}
	meteredStorageDriver, err := newMeteredStorageDriver(driver, c.S3.Bucket)
	if err != nil {
		return nil, err
	}
	storage := &converter.ExternalStorage{Drivers: []converter.StorageDriver{meteredStorageDriver}, PayloadSizeThreshold: c.PayloadSizeThresholdBytes}
	if c.Mode == ModeReadOnly {
		storage.DriverSelector = readOnlySelector{}
	}
	return storage, nil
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
