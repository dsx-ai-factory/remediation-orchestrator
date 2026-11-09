// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"flag"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalstorage"
)

// Checks server and replay configuration through defaults, environment variables,
// flags, and flags overriding invalid environment values. Rejection cases cover
// malformed, empty, overflowing, or zero sizes; invalid booleans, flags, and modes;
// and a missing storage destination.
func TestTemporalExternalStorageConfig(t *testing.T) {
	const envPrefix = "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_"
	const flagPrefix = "--temporal-external-storage-"
	defaults := temporalstorage.DefaultConfig()
	configured := temporalstorage.Config{
		Mode: temporalstorage.ModeReadWrite, Backend: temporalstorage.BackendS3, PayloadSizeThresholdBytes: 1024, MaxPayloadSizeBytes: 4096,
		S3: temporalstorage.S3Config{Bucket: "payloads", Region: "us-east-1", Endpoint: "https://s3.example.com", UsePathStyle: true},
	}
	gcsConfigured := defaults
	gcsConfigured.Mode = temporalstorage.ModeReadOnly
	gcsConfigured.Backend = temporalstorage.BackendGCS
	gcsConfigured.GCS.Bucket = "payloads"
	for _, standalone := range []bool{false, true} {
		name := "server"
		if standalone {
			name = "replay"
		}
		t.Run(name, func(t *testing.T) {
			for _, entry := range os.Environ() {
				key, _, _ := strings.Cut(entry, "=")
				if strings.HasPrefix(key, envPrefix) {
					t.Setenv(key, "")
					if err := os.Unsetenv(key); err != nil {
						t.Fatal(err)
					}
				}
			}
			for _, tc := range []struct {
				name    string
				env     map[string]string
				args    []string
				want    temporalstorage.Config
				wantErr string
			}{
				{name: "disabled by default", want: defaults},
				{
					name: "GCS is the default backend",
					env:  map[string]string{"MODE": temporalstorage.ModeReadOnly, "GCS_BUCKET": "payloads"},
					want: gcsConfigured,
				},
				{
					name: "GCS environment without AWS settings",
					env:  map[string]string{"MODE": temporalstorage.ModeReadOnly, "BACKEND": temporalstorage.BackendGCS, "GCS_BUCKET": "payloads"},
					want: gcsConfigured,
				},
				{
					name: "GCS flags override environment",
					env:  map[string]string{"MODE": "invalid", "BACKEND": "invalid", "GCS_BUCKET": "other"},
					args: []string{flagPrefix + "mode=read-only", flagPrefix + "backend=gcs", flagPrefix + "gcs-bucket=payloads"},
					want: gcsConfigured,
				},
				{name: "unknown backend", env: map[string]string{"MODE": temporalstorage.ModeReadOnly, "BACKEND": "unknown"}, wantErr: "backend must be"},
				{name: "missing GCS bucket", env: map[string]string{"MODE": temporalstorage.ModeReadOnly, "BACKEND": temporalstorage.BackendGCS}, wantErr: "GCS bucket is required"},
				{
					name: "environment",
					env: map[string]string{
						"MODE": temporalstorage.ModeReadWrite, "BACKEND": temporalstorage.BackendS3, "S3_BUCKET": configured.S3.Bucket,
						"S3_REGION": configured.S3.Region, "S3_ENDPOINT": configured.S3.Endpoint,
						"S3_USE_PATH_STYLE": "true", "PAYLOAD_SIZE_THRESHOLD_BYTES": "1024", "MAX_PAYLOAD_SIZE_BYTES": "4096",
					},
					want: configured,
				},
				{
					name: "flags",
					args: []string{
						flagPrefix + "mode=read-write", flagPrefix + "backend=s3", flagPrefix + "s3-bucket=payloads",
						flagPrefix + "s3-region=us-east-1", flagPrefix + "s3-endpoint=https://s3.example.com",
						flagPrefix + "s3-use-path-style=true", flagPrefix + "payload-size-threshold-bytes=1024",
						flagPrefix + "max-payload-size-bytes=4096",
					},
					want: configured,
				},
				{
					name: "flags override invalid environment",
					env: map[string]string{
						"MODE": "invalid", "S3_BUCKET": "environment-bucket", "S3_REGION": configured.S3.Region,
						"S3_USE_PATH_STYLE": "invalid", "PAYLOAD_SIZE_THRESHOLD_BYTES": "invalid",
					},
					args: []string{
						flagPrefix + "mode=read-only", flagPrefix + "backend=s3", flagPrefix + "s3-bucket=flag-bucket",
						flagPrefix + "s3-use-path-style=false", flagPrefix + "payload-size-threshold-bytes=1800000",
					},
					want: temporalstorage.Config{
						Mode: temporalstorage.ModeReadOnly, Backend: temporalstorage.BackendS3, PayloadSizeThresholdBytes: defaults.PayloadSizeThresholdBytes,
						MaxPayloadSizeBytes: defaults.MaxPayloadSizeBytes,
						S3:                  temporalstorage.S3Config{Bucket: "flag-bucket", Region: configured.S3.Region},
					},
				},
				{name: "invalid threshold", env: map[string]string{"PAYLOAD_SIZE_THRESHOLD_BYTES": "large"}, wantErr: "parse " + envPrefix + "PAYLOAD_SIZE_THRESHOLD_BYTES"},
				{name: "threshold with suffix", env: map[string]string{"PAYLOAD_SIZE_THRESHOLD_BYTES": "1800000oops"}, wantErr: "parse " + envPrefix + "PAYLOAD_SIZE_THRESHOLD_BYTES"},
				{name: "empty maximum", env: map[string]string{"MAX_PAYLOAD_SIZE_BYTES": ""}, wantErr: "parse " + envPrefix + "MAX_PAYLOAD_SIZE_BYTES"},
				{name: "overflow", env: map[string]string{"MAX_PAYLOAD_SIZE_BYTES": "99999999999999999999"}, wantErr: "parse " + envPrefix + "MAX_PAYLOAD_SIZE_BYTES"},
				{name: "invalid boolean", env: map[string]string{"S3_USE_PATH_STYLE": "yes"}, wantErr: "parse " + envPrefix + "S3_USE_PATH_STYLE"},
				{name: "invalid flag", args: []string{flagPrefix + "payload-size-threshold-bytes=large"}, wantErr: "invalid value"},
				{name: "unknown mode", env: map[string]string{"MODE": "invalid"}, wantErr: "mode must be"},
				{name: "missing destination", env: map[string]string{"MODE": temporalstorage.ModeReadOnly}, wantErr: "GCS bucket is required"},
				{name: "missing S3 destination", env: map[string]string{"MODE": temporalstorage.ModeReadOnly, "BACKEND": temporalstorage.BackendS3}, wantErr: "S3 bucket and region are required"},
				{name: "zero threshold", env: map[string]string{"MODE": temporalstorage.ModeReadWrite, "PAYLOAD_SIZE_THRESHOLD_BYTES": "0"}, wantErr: "payload sizes must be positive"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					for key, value := range tc.env {
						t.Setenv(envPrefix+key, value)
					}
					fs := flag.NewFlagSet(t.Name(), flag.ContinueOnError)
					fs.SetOutput(io.Discard)
					var storage *temporalstorage.Config
					var finalize func() error
					if standalone {
						storage = &temporalstorage.Config{}
						RegisterTemporalExternalStorageFlags(storage, fs)
						finalize = func() error { return FinalizeTemporalExternalStorageConfigFromFlagsAndEnv(storage, fs) }
					} else {
						cfg := NewConfigFromFlagSet(fs)
						storage = &cfg.TemporalExternalStorage
						finalize = func() error { return FinalizeConfigFromFlagsAndEnv(cfg, fs) }
					}
					err := fs.Parse(tc.args)
					if err == nil {
						err = finalize()
					}
					if err == nil {
						err = storage.Validate()
					}
					if tc.wantErr != "" {
						if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
							t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if *storage != tc.want {
						t.Fatalf("storage = %+v, want %+v", *storage, tc.want)
					}
				})
			}
		})
	}
}
