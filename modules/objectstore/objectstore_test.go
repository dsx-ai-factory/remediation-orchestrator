// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestModuleFileSourceSpecs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		moduleName string
		wantName   string
	}{
		{
			name:       "default objectstore name",
			moduleName: "objectstore",
			wantName:   "ObjectStoreFileSource",
		},
		{
			name:       "custom objectstore name",
			moduleName: "objectstore_reports",
			wantName:   "objectstore_reports",
		},
	}

	cfg := &ModuleConfig{
		Backend:         "s3",
		BucketName:      "bucket",
		AccessKeyID:     "key",
		SecretAccessKey: "secret",
		BaseEndpoint:    "http://localhost:0",
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m, err := NewModule(tt.moduleName, cfg, worker.NewMockWorker())
			if err != nil {
				t.Fatalf("NewModule: %v", err)
			}

			specs := m.FileSourceSpecs()
			if len(specs) != 1 {
				t.Fatalf("got %d file source specs, want 1", len(specs))
			}
			if specs[0].Name != tt.wantName {
				t.Fatalf("file source spec name = %q, want %q", specs[0].Name, tt.wantName)
			}
			if specs[0].Source != m.fileSource {
				t.Fatal("file source spec source differed from module file source")
			}
		})
	}
}

func TestNewModuleValidatesStaticConfigAndBuildsProviderLazily(t *testing.T) {
	t.Parallel()

	if _, err := NewModule("objectstore", &ModuleConfig{Backend: backendGCS}, worker.NewMockWorker()); err == nil {
		t.Fatal("NewModule succeeded with invalid static config")
	}

	cfg := &ModuleConfig{
		Backend:                   backendGCS,
		BucketName:                "bucket",
		SignerServiceAccountEmail: "maestro-gcs-signer@example.iam.gserviceaccount.com",
	}
	m, err := NewModule("objectstore", cfg, worker.NewMockWorker())
	if err != nil {
		t.Fatalf("NewModule: %v", err)
	}

	scopedProvider, ok := m.activity.objectStoreProvider.(*tenantScopedObjectStoreProvider)
	if !ok {
		t.Fatalf("activity provider = %T, want *tenantScopedObjectStoreProvider", m.activity.objectStoreProvider)
	}
	lazyProvider, ok := scopedProvider.provider.(*lazyObjectStoreProvider)
	if !ok {
		t.Fatalf("scoped provider = %T, want *lazyObjectStoreProvider", scopedProvider.provider)
	}
	if lazyProvider.provider != nil {
		t.Fatal("NewModule constructed backend provider before runtime use")
	}

	cfg.BucketName = "changed"
	if lazyProvider.config.BucketName != "bucket" {
		t.Fatalf("provider config bucket = %q, want copied original", lazyProvider.config.BucketName)
	}

	specs := m.FileSourceSpecs()
	if lazyProvider.provider != nil {
		t.Fatal("FileSourceSpecs constructed backend provider before runtime use")
	}
	if len(specs) != 1 {
		t.Fatalf("got %d file source specs, want 1", len(specs))
	}

	fileSource, ok := specs[0].Source.(*FileSource)
	if !ok {
		t.Fatalf("file source spec source = %T, want *FileSource", specs[0].Source)
	}
	if fileSource.objectStoreProvider != scopedProvider {
		t.Fatal("file source spec does not share module tenant-scoped provider")
	}
}

func TestModuleConfigValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		config  ModuleConfig
		wantErr string
	}{
		{
			name: "s3",
			config: ModuleConfig{
				Backend:         "s3",
				BucketName:      "bucket",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
				BaseEndpoint:    "http://localhost:0",
			},
		},
		{
			name: "default s3 rejects gcs signer",
			config: ModuleConfig{
				BucketName:                "bucket",
				AccessKeyID:               "key",
				SecretAccessKey:           "secret",
				BaseEndpoint:              "http://localhost:0",
				SignerServiceAccountEmail: "maestro-gcs-signer@example.iam.gserviceaccount.com",
			},
			wantErr: "signer service account email is only supported for gcs backend",
		},
		{
			name: "s3 rejects gcs credentials file",
			config: ModuleConfig{
				BucketName:      "bucket",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
				BaseEndpoint:    "http://localhost:0",
				CredentialsFile: "/etc/secrets/gcp/credentials.json",
			},
			wantErr: "credentials file is only supported for gcs backend",
		},
		{
			name: "s3 role arn requires region",
			config: ModuleConfig{
				BucketName:      "bucket",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
				BaseEndpoint:    "http://localhost:0",
				RoleArn:         "arn:aws:iam::123456789012:role/example-writer",
			},
			wantErr: "region must be specified when role arn is set",
		},
		{
			name:   "gcs",
			config: ModuleConfig{Backend: "gcs", BucketName: "bucket"},
		},
		{
			name: "gcs with signer",
			config: ModuleConfig{
				Backend:                   "gcs",
				BucketName:                "bucket",
				SignerServiceAccountEmail: "maestro-gcs-signer@example.iam.gserviceaccount.com",
			},
		},
		{
			name: "gcs with credentials file",
			config: ModuleConfig{
				Backend:         "gcs",
				BucketName:      "bucket",
				CredentialsFile: "/etc/secrets/gcp/credentials.json",
			},
		},
		{
			name: "gcs rejects relative credentials file",
			config: ModuleConfig{
				Backend:         "gcs",
				BucketName:      "bucket",
				CredentialsFile: "credentials.json",
			},
			wantErr: "credentials file must be an absolute non-root path",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.config.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Validate error = %q, want substring %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestNewProvider(t *testing.T) {
	// STORAGE_EMULATOR_HOST lets storage.NewClient skip ADC discovery so the GCS
	// path succeeds in CI without credentials. NewClient makes no network calls
	// at construction, so the dead port is fine.
	t.Setenv("STORAGE_EMULATOR_HOST", "localhost:0")

	tests := []struct {
		name   string
		config ModuleConfig
	}{
		{
			name: "s3",
			config: ModuleConfig{
				Backend:         "s3",
				BucketName:      "bucket",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
				BaseEndpoint:    "http://localhost:0",
			},
		},
		{
			name:   "gcs",
			config: ModuleConfig{Backend: "gcs", BucketName: "bucket"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider, err := newProvider(context.Background(), &tt.config)
			if err != nil {
				t.Fatalf("newProvider: %v", err)
			}
			if provider == nil {
				t.Fatal("expected non-nil provider")
			}
		})
	}
}

func TestValidatePresignedURLDuration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		duration     string
		wantDuration time.Duration
		wantError    error
	}{
		{
			name:         "valid duration",
			duration:     "1h",
			wantDuration: 1 * time.Hour,
			wantError:    nil,
		},
		{
			name:         "zero",
			duration:     "0s",
			wantDuration: 0,
			wantError:    fmt.Errorf("duration must be greater than 0"),
		},
		{
			name:         "negative duration",
			duration:     "-1s",
			wantDuration: 0,
			wantError:    fmt.Errorf("duration must be greater than 0"),
		},
		{
			name:         "exceeds max duration",
			duration:     "169h",
			wantDuration: 0,
			wantError:    fmt.Errorf("duration cannot exceed 168h0m0s"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			duration, err := validatePresignedURLDuration(tt.duration)
			if tt.wantError != nil {
				if err == nil {
					t.Errorf("expected error, got nil")
				}
				if err != nil && err.Error() != tt.wantError.Error() {
					t.Errorf("expected error %q, got %q", tt.wantError.Error(), err.Error())
				}
			} else {
				if err != nil {
					t.Errorf("expected no error, got %q", err.Error())
				}
				if duration != tt.wantDuration {
					t.Errorf("expected duration %q, got %q", tt.wantDuration, duration)
				}
			}
		})
	}
}

func TestValidateUploadText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		text      string
		wantError string
	}{
		{
			name: "small text",
			text: `{"node": "node-1"}`,
		},
		{
			name:      "empty",
			text:      "",
			wantError: "text is empty",
		},
		{
			name: "at the limit",
			text: strings.Repeat("a", maxUploadTextBytes),
		},
		{
			name:      "over the limit",
			text:      strings.Repeat("a", maxUploadTextBytes+1),
			wantError: "text is too large (1048577 bytes, max 1048576); use upload_file for larger content",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateUploadText(tt.text)
			if tt.wantError == "" {
				if err != nil {
					t.Errorf("expected no error, got %q", err.Error())
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error %q, got nil", tt.wantError)
			}
			if err.Error() != tt.wantError {
				t.Errorf("expected error %q, got %q", tt.wantError, err.Error())
			}
		})
	}
}
