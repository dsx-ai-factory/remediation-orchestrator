// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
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

func TestModuleDestination(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		config ModuleConfig
		want   Destination
	}{
		{
			name: "default S3 backend",
			config: ModuleConfig{
				BucketName:      "results",
				AccessKeyID:     "key",
				SecretAccessKey: "secret",
				BaseEndpoint:    "https://objects.example.com/storage",
			},
			want: Destination{Backend: backendS3, Bucket: "results"},
		},
		{
			name: "GCS backend",
			config: ModuleConfig{
				Backend:      backendGCS,
				BucketName:   "results",
				BaseEndpoint: "https://unused.example.com",
			},
			want: Destination{Backend: backendGCS, Bucket: "results"},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m, err := NewModule("objectstore", &tc.config, worker.NewMockWorker())
			if err != nil {
				t.Fatalf("NewModule: %v", err)
			}
			tc.config.BucketName = "changed"

			got := m.Destination()
			if got != tc.want {
				t.Fatalf("Destination = %+v, want %+v", got, tc.want)
			}
		})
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

func TestModuleConfigWebIdentityValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		change  func(*ModuleConfig)
		wantErr string
	}{
		{name: "web identity without static keys"},
		{
			name:   "explicit STS session duration",
			change: func(c *ModuleConfig) { c.WebIdentitySessionDuration = 2 * time.Hour },
		},
		{
			name:    "STS session duration below minimum",
			change:  func(c *ModuleConfig) { c.WebIdentitySessionDuration = 14 * time.Minute },
			wantErr: "between 15m and 12h",
		},
		{
			name:    "STS session duration above maximum",
			change:  func(c *ModuleConfig) { c.WebIdentitySessionDuration = 13 * time.Hour },
			wantErr: "between 15m and 12h",
		},
		{
			name:    "fractional STS session seconds",
			change:  func(c *ModuleConfig) { c.WebIdentitySessionDuration = time.Hour + time.Millisecond },
			wantErr: "whole number of seconds",
		},
		{
			name: "STS session duration without web identity",
			change: func(c *ModuleConfig) {
				c.WebIdentityTokenFile = ""
				c.WebIdentitySessionDuration = 2 * time.Hour
			},
			wantErr: "web_identity_session_duration requires S3 web_identity_token_file",
		},
		{
			name:   "default s3 backend",
			change: func(c *ModuleConfig) { c.Backend = "" },
		},
		{
			name:    "missing role",
			change:  func(c *ModuleConfig) { c.RoleArn = "" },
			wantErr: "role arn must be specified",
		},
		{
			name:    "missing region",
			change:  func(c *ModuleConfig) { c.Region = "" },
			wantErr: "region must be specified",
		},
		{
			name:    "relative token path",
			change:  func(c *ModuleConfig) { c.WebIdentityTokenFile = "jwt_svid" },
			wantErr: "absolute non-root path",
		},
		{
			name:    "root token path",
			change:  func(c *ModuleConfig) { c.WebIdentityTokenFile = "/" },
			wantErr: "absolute non-root path",
		},
		{
			name:    "mixed static access key",
			change:  func(c *ModuleConfig) { c.AccessKeyID = "key" },
			wantErr: "cannot be combined with static access keys",
		},
		{
			name:    "mixed static secret key",
			change:  func(c *ModuleConfig) { c.SecretAccessKey = "secret" },
			wantErr: "cannot be combined with static access keys",
		},
		{
			name:    "gcs rejects s3 web identity setting",
			change:  func(c *ModuleConfig) { c.Backend = backendGCS },
			wantErr: "only supported for s3 backend",
		},
		{
			name:    "no token or static keys",
			change:  func(c *ModuleConfig) { c.WebIdentityTokenFile = "" },
			wantErr: "access key id must be specified",
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := ModuleConfig{
				Backend:              backendS3,
				BucketName:           "results",
				BaseEndpoint:         "https://s3.us-east-2.amazonaws.com",
				Region:               "us-east-2",
				RoleArn:              "arn:aws:iam::123456789012:role/example-writer",
				WebIdentityTokenFile: "/var/run/objectstore/jwt_svid",
			}
			if tt.change != nil {
				tt.change(&cfg)
			}
			err := cfg.Validate()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Validate() = %v, want error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v", err)
			}
			// A mounted token may arrive after module loading, so validation must remain local.
			if _, err := NewModule("objectstore_results", &cfg, worker.NewMockWorker()); err != nil {
				t.Fatalf("NewModule() = %v", err)
			}
		})
	}
}

func TestWebIdentityOnboardingConfiguration(t *testing.T) {
	t.Parallel()

	fields := make(map[string]modules.FormField)
	for _, group := range (ModuleConfig{}).ConfigDescriptor().FieldGroups {
		for _, row := range group.Rows {
			for _, field := range row.Fields {
				fields[field.JSONPath] = field
			}
		}
	}
	for _, key := range []string{"web_identity_token_file", "role_arn", "region", "access_key_id", "secret_access_key"} {
		field, ok := fields[key]
		if !ok {
			t.Fatalf("onboarding form is missing %q", key)
		}
		if field.Type != "text" || field.Required {
			t.Errorf("onboarding field %q = %+v, want optional text", key, field)
		}
	}
	if got := fields["web_identity_token_file"].Placeholder; got != "" {
		t.Errorf("Web Identity token path placeholder = %q, want no default", got)
	}
	if field := fields["web_identity_session_duration"]; field.Type != "duration" || field.Required || field.Placeholder != "" {
		t.Errorf("Web Identity session duration field = %+v, want optional duration without a default", field)
	}
	for _, key := range []string{"access_key_id", "secret_access_key"} {
		if !strings.Contains(fields[key].HelpText, "unless web_identity_token_file is set") {
			t.Errorf("onboarding help for %q does not explain Web Identity credentials", key)
		}
	}

	parsed, err := modules.ParseModuleTOMLInput("objectstore", `
bucket_name = "results"
base_endpoint = "https://s3.us-east-2.amazonaws.com"
region = "us-east-2"
role_arn = "arn:aws:iam::123456789012:role/example-writer"
web_identity_token_file = "/var/run/objectstore/jwt_svid"
web_identity_session_duration = "2h"
`)
	if err != nil {
		t.Fatalf("parse onboarding TOML: %v", err)
	}
	cfg, ok := parsed.(*ModuleConfig)
	if !ok {
		t.Fatalf("parsed config = %T, want *ModuleConfig", parsed)
	}
	if cfg.WebIdentityTokenFile != "/var/run/objectstore/jwt_svid" || cfg.RoleArn != "arn:aws:iam::123456789012:role/example-writer" || cfg.Region != "us-east-2" {
		t.Fatalf("onboarding payload lost Web Identity configuration: %+v", cfg)
	}
	if cfg.WebIdentitySessionDuration != 2*time.Hour {
		t.Errorf("onboarding session duration = %s, want 2h", cfg.WebIdentitySessionDuration)
	}
	if cfg.AccessKeyID != "" || cfg.SecretAccessKey != "" {
		t.Fatal("onboarding payload populated omitted static credentials")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate onboarding Web Identity configuration: %v", err)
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
