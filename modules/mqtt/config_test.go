// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestConnectionConfigSessionIDs(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   string
		cfg  ModuleConfig
		want string
	}{
		{name: "default tenant generated", want: "maestro-mqtt"},
		{name: "named tenant generated", id: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", want: "maestro-mqtt-aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"},
		{name: "named tenant explicit", id: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", cfg: ModuleConfig{MQTTClientID: "operator-client"}, want: "operator-client"},
		{name: "default tenant explicit", cfg: ModuleConfig{MQTTClientID: "operator-client"}, want: "operator-client"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.id != "" {
				ctx = tenantcontext.WithTenantUUIDInContext(ctx, tc.id)
			}
			connected, err := tc.cfg.connectionConfig(ctx)
			if err != nil || connected.MQTTClientID != tc.want {
				t.Fatalf("client ID = %q, error = %v; want %q", connected.MQTTClientID, err, tc.want)
			}
			if tc.cfg.MQTTClientID != "" && tc.cfg.MQTTClientID != "operator-client" {
				t.Fatalf("connection mutated operator configuration: %q", tc.cfg.MQTTClientID)
			}
		})
	}
}

func TestConnectionConfigRejectsNonDefaultTenantWithoutUUID(t *testing.T) {
	cfg := ModuleConfig{BrokerURL: "tcp://broker:1883"}
	ctx := tenantcontext.WithTenantIDInContext(t.Context(), "another-tenant")
	if _, err := cfg.connectionConfig(ctx); err == nil || !strings.Contains(err.Error(), "tenant UUID is required") {
		t.Fatalf("non-default tenant without UUID: %v", err)
	}
}

func TestModuleConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     ModuleConfig
		wantErr string
	}{
		{
			name:    "missing broker",
			cfg:     ModuleConfig{},
			wantErr: "broker_url is required",
		},
		{
			name: "plaintext broker only",
			cfg: ModuleConfig{
				BrokerURL: "tcp://localhost:1883",
			},
		},
		{
			name: "invalid auth method",
			cfg: ModuleConfig{
				BrokerURL:  "tcp://localhost:1883",
				AuthMethod: "basic",
			},
			wantErr: "auth_method must be one of: none, oauth2",
		},
		{
			name: "tls broker requires root ca path",
			cfg: ModuleConfig{
				BrokerURL: "ssl://broker.example.com:1883",
			},
			wantErr: "root_ca_path is required for TLS brokers",
		},
		{
			name: "tls broker defaults to oauth2 and requires token url",
			cfg: ModuleConfig{
				BrokerURL:  "ssl://broker.example.com:1883",
				RootCAPath: "/secrets/ca.pem",
			},
			wantErr: "ssa_token_url is required for OAuth2 auth",
		},
		{
			name: "oauth2 requires client id",
			cfg: ModuleConfig{
				BrokerURL:   "tcp://nats.event-bus.svc:1883",
				AuthMethod:  "oauth2",
				SSATokenURL: "https://ssa.example.com/token",
			},
			wantErr: "client_id is required for OAuth2 auth",
		},
		{
			name: "oauth2 requires client secret path",
			cfg: ModuleConfig{
				BrokerURL:   "tcp://nats.event-bus.svc:1883",
				AuthMethod:  "oauth2",
				SSATokenURL: "https://ssa.example.com/token",
				ClientID:    "maestro",
			},
			wantErr: "client_secret_path is required for OAuth2 auth",
		},
		{
			name: "tls oauth2 broker complete",
			cfg: ModuleConfig{
				BrokerURL:        "tls://broker.example.com:4222",
				SSATokenURL:      "https://ssa.example.com/token",
				ClientID:         "maestro",
				ClientSecretPath: "/secrets/client-secret",
				RootCAPath:       "/secrets/ca.pem",
			},
		},
		{
			name: "in cluster tcp oauth2 broker complete",
			cfg: ModuleConfig{
				BrokerURL:        "tcp://nats.event-bus.svc:1883",
				AuthMethod:       "oauth2",
				SSATokenURL:      "https://ssa.example.com/token",
				ClientID:         "maestro",
				ClientSecretPath: "/secrets/client-secret",
			},
		},
		{
			name: "tls broker with explicit no auth",
			cfg: ModuleConfig{
				BrokerURL:  "ssl://broker.example.com:1883",
				AuthMethod: "none",
				RootCAPath: "/secrets/ca.pem",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("Validate() error = nil, want %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Validate() error = %q, want containing %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestModuleConfigAuthMethod(t *testing.T) {
	tests := []struct {
		name string
		cfg  ModuleConfig
		want string
	}{
		{
			name: "plaintext defaults to none",
			cfg:  ModuleConfig{BrokerURL: "tcp://localhost:1883"},
			want: authMethodNone,
		},
		{
			name: "tls defaults to oauth2",
			cfg:  ModuleConfig{BrokerURL: "ssl://broker.example.com:1883"},
			want: authMethodOAuth2,
		},
		{
			name: "explicit oauth2 on plaintext",
			cfg:  ModuleConfig{BrokerURL: "tcp://nats.event-bus.svc:1883", AuthMethod: "oauth2"},
			want: authMethodOAuth2,
		},
		{
			name: "normalizes case",
			cfg:  ModuleConfig{BrokerURL: "tcp://nats.event-bus.svc:1883", AuthMethod: "OAuth2"},
			want: authMethodOAuth2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.authMethod(); got != tt.want {
				t.Fatalf("authMethod() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestModuleConfigUsesTLS(t *testing.T) {
	tests := []struct {
		brokerURL string
		want      bool
	}{
		{brokerURL: "ssl://broker.example.com:1883", want: true},
		{brokerURL: "tls://broker.example.com:4222", want: true},
		{brokerURL: "tcp://localhost:1883", want: false},
		{brokerURL: "mqtt://broker.example.com:1883", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.brokerURL, func(t *testing.T) {
			got := (ModuleConfig{BrokerURL: tt.brokerURL}).usesTLS()
			if got != tt.want {
				t.Fatalf("usesTLS() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestModuleConfigScope(t *testing.T) {
	if got := (ModuleConfig{}).scope(); got != "mqtt" {
		t.Fatalf("default scope = %q, want %q", got, "mqtt")
	}
	if got := (ModuleConfig{Scope: "nats"}).scope(); got != "nats" {
		t.Fatalf("custom scope = %q, want %q", got, "nats")
	}
}
