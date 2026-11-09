// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"flag"
	"strconv"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalstorage"
)

// RegisterTemporalExternalStorageFlags shares the server's storage options with tools such as replay.
func RegisterTemporalExternalStorageFlags(c *temporalstorage.Config, fs *flag.FlagSet) {
	newTemporalExternalStorageOptions(c).registerFlags(fs)
}

// FinalizeTemporalExternalStorageConfigFromFlagsAndEnv applies environment values after parsing flags.
func FinalizeTemporalExternalStorageConfigFromFlagsAndEnv(c *temporalstorage.Config, fs *flag.FlagSet) error {
	return newTemporalExternalStorageOptions(c).processEnvVars(fs)
}

func newTemporalExternalStorageOptions(c *temporalstorage.Config) configOptions {
	defaults := temporalstorage.DefaultConfig()
	return configOptions{
		stringOptions: []configOption[string]{
			{
				destination:  &c.Mode,
				defaultValue: defaults.Mode,
				description:  "Temporal payload storage mode: disabled, read-only, or read-write; applies to all tenants and requires a restart",
				flagName:     "temporal-external-storage-mode",
				envName:      "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_MODE",
			},
			{
				destination:  &c.Backend,
				defaultValue: defaults.Backend,
				description:  "Temporal payload storage backend: s3 or gcs",
				flagName:     "temporal-external-storage-backend",
				envName:      "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_BACKEND",
			},
			{
				destination:  &c.GCS.Bucket,
				defaultValue: defaults.GCS.Bucket,
				description:  "GCS bucket for offloaded Temporal payloads; uses Google Application Default Credentials",
				flagName:     "temporal-external-storage-gcs-bucket",
				envName:      "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_GCS_BUCKET",
			},
			{
				destination:  &c.S3.Bucket,
				defaultValue: defaults.S3.Bucket,
				description:  "S3 bucket for offloaded Temporal payloads",
				flagName:     "temporal-external-storage-s3-bucket",
				envName:      "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_S3_BUCKET",
			},
			{
				destination:  &c.S3.Region,
				defaultValue: defaults.S3.Region,
				description:  "S3 region for offloaded Temporal payloads",
				flagName:     "temporal-external-storage-s3-region",
				envName:      "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_S3_REGION",
			},
			{
				destination:  &c.S3.Endpoint,
				defaultValue: defaults.S3.Endpoint,
				description:  "optional S3-compatible endpoint for offloaded Temporal payloads",
				flagName:     "temporal-external-storage-s3-endpoint",
				envName:      "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_S3_ENDPOINT",
			},
		},
		boolOptions: []configOption[bool]{
			{
				destination:  &c.S3.UsePathStyle,
				defaultValue: defaults.S3.UsePathStyle,
				description:  "use path-style S3 requests for offloaded Temporal payloads",
				flagName:     "temporal-external-storage-s3-use-path-style",
				envName:      "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_S3_USE_PATH_STYLE",
			},
		},
		intOptions: []configOption[int]{
			{
				destination:   &c.PayloadSizeThresholdBytes,
				defaultValue:  defaults.PayloadSizeThresholdBytes,
				description:   "payload size in bytes after compression at which to offload to object storage",
				flagName:      "temporal-external-storage-payload-size-threshold-bytes",
				envName:       "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_PAYLOAD_SIZE_THRESHOLD_BYTES",
				parseEnvValue: strconv.Atoi,
			},
			{
				destination:   &c.MaxPayloadSizeBytes,
				defaultValue:  defaults.MaxPayloadSizeBytes,
				description:   "maximum encoded Temporal payload size in bytes accepted by object storage",
				flagName:      "temporal-external-storage-max-payload-size-bytes",
				envName:       "MAESTRO_TEMPORAL_EXTERNAL_STORAGE_MAX_PAYLOAD_SIZE_BYTES",
				parseEnvValue: strconv.Atoi,
			},
		},
	}
}
