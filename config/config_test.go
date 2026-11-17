// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"flag"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTemporalPayloadCompressionConfig(t *testing.T) {
	for _, tt := range []struct {
		name     string
		envValue string
		envSet   bool
		args     []string
		want     bool
		wantErr  string
	}{
		{name: "default", want: true},
		{name: "environment", envValue: "true", envSet: true, want: true},
		{name: "environment disables", envValue: "false", envSet: true},
		{name: "flag", args: []string{"--temporal-payload-compression=true"}, want: true},
		{name: "flag overrides environment", envValue: "true", envSet: true, args: []string{"--temporal-payload-compression=false"}},
		{name: "flag enables over environment", envValue: "false", envSet: true, args: []string{"--temporal-payload-compression=true"}, want: true},
		// A deployment typo must fail startup rather than silently disable compression.
		{name: "invalid environment", envValue: "tru", envSet: true, wantErr: "parse MAESTRO_TEMPORAL_PAYLOAD_COMPRESSION"},
		// An empty rendered value is a configuration error, not an omitted setting.
		{name: "empty environment", envSet: true, wantErr: "parse MAESTRO_TEMPORAL_PAYLOAD_COMPRESSION"},
		// An explicit flag must bypass even a malformed lower-priority environment value.
		{name: "flag overrides invalid environment", envValue: "tru", envSet: true, args: []string{"--temporal-payload-compression=true"}, want: true},
		// A malformed CLI value must fail startup rather than silently disable compression.
		{name: "invalid flag", args: []string{"--temporal-payload-compression=invalid"}, wantErr: "invalid boolean value"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MAESTRO_TEMPORAL_PAYLOAD_COMPRESSION", tt.envValue)
			if !tt.envSet {
				if err := os.Unsetenv("MAESTRO_TEMPORAL_PAYLOAD_COMPRESSION"); err != nil {
					t.Fatal(err)
				}
			}
			fs := flag.NewFlagSet(t.Name(), flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			cfg := NewConfigFromFlagSet(fs)
			err := fs.Parse(tt.args)
			if err == nil {
				err = FinalizeConfigFromFlagsAndEnv(cfg, fs)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("config error = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.TemporalPayloadCompression != tt.want {
				t.Fatalf("TemporalPayloadCompression = %v, want %v", cfg.TemporalPayloadCompression, tt.want)
			}
		})
	}
}

func TestProcessEnvVarsTemporalAPIKey(t *testing.T) {
	t.Setenv("MAESTRO_TEMPORAL_API_KEY", "test-api-key")

	cfg := Config{}
	options := []configOption[string]{
		{
			destination:  &cfg.TemporalAPIKey,
			defaultValue: "",
			envName:      "MAESTRO_TEMPORAL_API_KEY",
		},
	}

	if err := processEnvVars(options, nil); err != nil {
		t.Fatalf("process environment variables: %v", err)
	}

	if cfg.TemporalAPIKey != "test-api-key" {
		t.Fatalf("TemporalAPIKey = %q, want test-api-key", cfg.TemporalAPIKey)
	}
}

func TestDisableStartupSchemaMigrationsDefault(t *testing.T) {
	cfg := configFromArgs(t)

	if cfg.DisableStartupSchemaMigrations {
		t.Fatal("DisableStartupSchemaMigrations = true, want false")
	}
}

func TestDisableStartupSchemaMigrationsEnv(t *testing.T) {
	t.Setenv("MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS", "true")

	cfg := configFromArgs(t)

	if !cfg.DisableStartupSchemaMigrations {
		t.Fatal("DisableStartupSchemaMigrations = false, want true")
	}
}

func TestDisableStartupSchemaMigrationsFlag(t *testing.T) {
	cfg := configFromArgs(t, "-disable-startup-schema-migrations")

	if !cfg.DisableStartupSchemaMigrations {
		t.Fatal("DisableStartupSchemaMigrations = false, want true")
	}
}

func TestDisableStartupSchemaMigrationsFlagFalseOverridesEnv(t *testing.T) {
	t.Setenv("MAESTRO_DISABLE_STARTUP_SCHEMA_MIGRATIONS", "true")

	cfg := configFromArgs(t, "-disable-startup-schema-migrations=false")

	if cfg.DisableStartupSchemaMigrations {
		t.Fatal("DisableStartupSchemaMigrations = true, want false")
	}
}

func TestDBConnectionStringFlagOverridesEnv(t *testing.T) {
	t.Setenv("MAESTRO_DB_CONNECTION_STRING", "env-db")

	cfg := configFromArgs(t, "-db-connection-string=flag-db")

	if cfg.DBConnectionString != "flag-db" {
		t.Fatalf("DBConnectionString = %q, want flag-db", cfg.DBConnectionString)
	}
}

func TestEnvironmentID(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		args     []string
		want     string
	}{
		{name: "default"},
		{name: "environment", envValue: "example-environment", want: "example-environment"},
		{
			name:     "flag overrides environment",
			envValue: "environment-value",
			args:     []string{"-environment-id=flag-value"},
			want:     "flag-value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MAESTRO_ENVIRONMENT_ID", tt.envValue)

			cfg := configFromArgs(t, tt.args...)

			if cfg.EnvironmentID != tt.want {
				t.Fatalf("EnvironmentID = %q, want %q", cfg.EnvironmentID, tt.want)
			}
		})
	}
}

func TestDBPoolMaxConnections(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		args     []string
		want     int
	}{
		{
			name: "default",
		},
		{
			name:     "environment",
			envValue: "48",
			want:     48,
		},
		{
			name:     "flag overrides environment",
			envValue: "48",
			args:     []string{"-db-pool-max-connections=24"},
			want:     24,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				t.Setenv("MAESTRO_DB_POOL_MAX_CONNECTIONS", tt.envValue)
			}

			cfg := configFromArgs(t, tt.args...)

			if cfg.DBPoolMaxConnections != tt.want {
				t.Fatalf("DBPoolMaxConnections = %d, want %d", cfg.DBPoolMaxConnections, tt.want)
			}
		})
	}
}

func TestTeleportAuthenticationConfiguration(t *testing.T) {
	t.Setenv("MAESTRO_ENABLE_TELEPORT_AUTH", "true")
	t.Setenv("MAESTRO_TELEPORT_ISSUER", "teleport.example.com")
	t.Setenv("MAESTRO_TELEPORT_AUDIENCE", "http://maestro.example.com:80")
	t.Setenv("MAESTRO_TELEPORT_JWKS_URL", "https://teleport.example.com/.well-known/jwks.json")

	cfg := configFromArgs(t)

	if !cfg.EnableTeleportAuth {
		t.Fatal("EnableTeleportAuth = false, want true")
	}
	if cfg.TeleportIssuer != "teleport.example.com" {
		t.Errorf("TeleportIssuer = %q", cfg.TeleportIssuer)
	}
	if cfg.TeleportAudience != "http://maestro.example.com:80" {
		t.Errorf("TeleportAudience = %q", cfg.TeleportAudience)
	}
	if cfg.TeleportJWKSURL != "https://teleport.example.com/.well-known/jwks.json" {
		t.Errorf("TeleportJWKSURL = %q", cfg.TeleportJWKSURL)
	}
}

func TestNVProxyRequiresExplicitTrust(t *testing.T) {
	t.Setenv("MAESTRO_DISABLE_NVPROXY_AUTH", "")
	if err := os.Unsetenv("MAESTRO_DISABLE_NVPROXY_AUTH"); err != nil {
		t.Fatal(err)
	}
	if cfg := configFromArgs(t); !cfg.DisableNVProxyAuth {
		t.Fatal("NVProxy authentication is enabled by default")
	}
	if cfg := configFromArgs(t, "--disable-nvproxy-auth=false"); cfg.DisableNVProxyAuth {
		t.Fatal("explicit validating-proxy opt-in was ignored")
	}
}

func TestAuthorizationProviderEnforcesByDefault(t *testing.T) {
	t.Setenv("MAESTRO_AUTHORIZATION_PROVIDER", "")
	if err := os.Unsetenv("MAESTRO_AUTHORIZATION_PROVIDER"); err != nil {
		t.Fatal(err)
	}
	if cfg := configFromArgs(t); cfg.AuthorizationProvider != AuthorizationProviderRBAC {
		t.Fatalf("default AuthorizationProvider = %q, want %q", cfg.AuthorizationProvider, AuthorizationProviderRBAC)
	}
	if cfg := configFromArgs(t, "--authorization-provider=none"); cfg.AuthorizationProvider != AuthorizationProviderNone {
		t.Fatalf("flag opt-out AuthorizationProvider = %q, want %q", cfg.AuthorizationProvider, AuthorizationProviderNone)
	}
	t.Setenv("MAESTRO_AUTHORIZATION_PROVIDER", "none")
	if cfg := configFromArgs(t); cfg.AuthorizationProvider != AuthorizationProviderNone {
		t.Fatalf("env opt-out AuthorizationProvider = %q, want %q", cfg.AuthorizationProvider, AuthorizationProviderNone)
	}
}

func TestOIDCAuthenticationConfiguration(t *testing.T) {
	issuers := `[{"issuer":"https://issuer.example.org","audience":"maestro","jwksUrl":"https://issuer.example.org/keys"}]`
	t.Setenv("MAESTRO_ENABLE_OIDC_AUTH", "true")
	t.Setenv("MAESTRO_TRUSTED_JWT_ISSUERS", issuers)

	cfg := configFromArgs(t)

	if !cfg.EnableOIDCAuth {
		t.Fatal("EnableOIDCAuth = false, want true")
	}
	if cfg.TrustedJWTIssuers != issuers {
		t.Fatalf("TrustedJWTIssuers = %q, want %q", cfg.TrustedJWTIssuers, issuers)
	}
}

func TestKubernetesAuthenticationConfiguration(t *testing.T) {
	t.Run("disabled by default", func(t *testing.T) {
		cfg := configFromArgs(t)
		if cfg.EnableKubernetesAuth {
			t.Fatal("Kubernetes authentication must be opt-in")
		}
	})
	t.Run("environment", func(t *testing.T) {
		t.Setenv("MAESTRO_ENABLE_KUBERNETES_AUTH", "true")
		t.Setenv("MAESTRO_KUBERNETES_AUTH_ISSUER", "https://kubernetes.example.com")
		t.Setenv("MAESTRO_KUBERNETES_AUTH_AUDIENCE", "script-delivery")
		t.Setenv("MAESTRO_KUBERNETES_AUTH_REVIEW_TIMEOUT", "3s")
		cfg := configFromArgs(t)
		if !cfg.EnableKubernetesAuth || cfg.KubernetesAuthIssuer != "https://kubernetes.example.com" ||
			cfg.KubernetesAuthAudience != "script-delivery" || cfg.KubernetesAuthReviewTimeout != 3*time.Second {
			t.Fatal("Kubernetes authentication environment configuration was not preserved")
		}
	})
}

func TestMaestroListenPortFlagOverridesEnv(t *testing.T) {
	t.Setenv("MAESTRO_LISTEN_PORT", "23456")

	cfg := configFromArgs(t, "-maestro-listen-port=12345")

	if cfg.MaestroListenPort != 12345 {
		t.Fatalf("MaestroListenPort = %d, want 12345", cfg.MaestroListenPort)
	}
}

func TestMaestroListenAddress(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		args     []string
		want     string
	}{
		{
			name: "default preserves all interfaces",
			want: "0.0.0.0",
		},
		{
			name:     "environment",
			envValue: "127.0.0.1",
			want:     "127.0.0.1",
		},
		{
			name:     "flag overrides environment",
			envValue: "0.0.0.0",
			args:     []string{"-maestro-listen-address=::1"},
			want:     "::1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("MAESTRO_LISTEN_ADDRESS", tt.envValue)
			if tt.envValue == "" {
				if err := os.Unsetenv("MAESTRO_LISTEN_ADDRESS"); err != nil {
					t.Fatalf("unset MAESTRO_LISTEN_ADDRESS: %v", err)
				}
			}
			cfg := configFromArgs(t, tt.args...)
			if cfg.MaestroListenAddress != tt.want {
				t.Fatalf("MaestroListenAddress = %q, want %q", cfg.MaestroListenAddress, tt.want)
			}
		})
	}
}

func TestAgentCallHomeConfiguration(t *testing.T) {
	t.Setenv("MAESTRO_ENABLE_AGENT_CALL_HOME", "true")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_LISTEN_ADDRESS", "127.0.0.1")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_LISTEN_PORT", "10443")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_REPLICA_ID", "maestro-2")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_REPLICA_DNS_DOMAIN", "maestro-headless.example.com")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_REPLICA_TLS_SERVER_NAME", "maestro.example.com")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_TRUST_DOMAIN", "example.com")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_TLS_CERT_FILE", "/certs/tls.crt")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_TLS_KEY_FILE", "/certs/tls.key")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_TLS_CA_FILE", "/certs/ca.crt")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_HEARTBEAT_INTERVAL", "15s")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_LEASE_DURATION", "45s")
	t.Setenv("MAESTRO_AGENT_CALL_HOME_OPERATION_TIMEOUT", "1m")

	cfg := configFromArgs(t)

	if !cfg.EnableAgentCallHome {
		t.Fatal("EnableAgentCallHome = false, want true")
	}
	if cfg.AgentCallHomeListenAddress != "127.0.0.1" || cfg.AgentCallHomeListenPort != 10443 {
		t.Fatalf("Agent call-home listen address = %s:%d", cfg.AgentCallHomeListenAddress, cfg.AgentCallHomeListenPort)
	}
	if cfg.AgentCallHomeReplicaID != "maestro-2" || cfg.AgentCallHomeReplicaDNSDomain != "maestro-headless.example.com" {
		t.Fatalf("Agent call-home replica route = %s.%s", cfg.AgentCallHomeReplicaID, cfg.AgentCallHomeReplicaDNSDomain)
	}
	if cfg.AgentCallHomeReplicaTLSName != "maestro.example.com" {
		t.Fatalf("AgentCallHomeReplicaTLSName = %q", cfg.AgentCallHomeReplicaTLSName)
	}
	if cfg.AgentCallHomeTrustDomain != "example.com" {
		t.Fatalf("AgentCallHomeTrustDomain = %q", cfg.AgentCallHomeTrustDomain)
	}
	if cfg.AgentCallHomeTLSCertFile != "/certs/tls.crt" || cfg.AgentCallHomeTLSKeyFile != "/certs/tls.key" || cfg.AgentCallHomeTLSCAFile != "/certs/ca.crt" {
		t.Fatal("Agent call-home TLS file configuration was not loaded")
	}
	if cfg.AgentCallHomeHeartbeatInterval != 15*time.Second || cfg.AgentCallHomeLeaseDuration != 45*time.Second || cfg.AgentCallHomeOperationTimeout != time.Minute {
		t.Fatal("Agent call-home timing configuration was not loaded")
	}
}

func TestAgentCallHomeDisabledByDefault(t *testing.T) {
	cfg := configFromArgs(t)

	if cfg.EnableAgentCallHome {
		t.Fatal("EnableAgentCallHome = true, want false")
	}
	if cfg.AgentCallHomeReplicaID != "" || cfg.AgentCallHomeReplicaDNSDomain != "" || cfg.AgentCallHomeReplicaTLSName != "" || cfg.AgentCallHomeTrustDomain != "" {
		t.Fatal("Agent call-home identity configuration must remain optional when disabled")
	}
	if cfg.AgentCallHomeTLSCertFile != "" || cfg.AgentCallHomeTLSKeyFile != "" || cfg.AgentCallHomeTLSCAFile != "" {
		t.Fatal("Agent call-home TLS configuration must remain optional when disabled")
	}
}

func TestEnablePprof(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		args     []string
		want     bool
	}{
		{
			name: "default",
			want: true,
		},
		{
			name:     "environment disables",
			envValue: "false",
		},
		{
			name: "flag disables",
			args: []string{"-enable-pprof=false"},
		},
		{
			name:     "flag enables over environment",
			envValue: "false",
			args:     []string{"-enable-pprof=true"},
			want:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				t.Setenv("MAESTRO_ENABLE_PPROF", tt.envValue)
			}

			cfg := configFromArgs(t, tt.args...)

			if cfg.EnablePprof != tt.want {
				t.Fatalf("EnablePprof = %t, want %t", cfg.EnablePprof, tt.want)
			}
		})
	}
}

func TestTemporalStickyWorkflowCacheSize(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		args     []string
		want     int
	}{
		{
			name: "default",
		},
		{
			name:     "environment",
			envValue: "512",
			want:     512,
		},
		{
			name:     "flag overrides environment",
			envValue: "512",
			args:     []string{"-temporal-sticky-workflow-cache-size=256"},
			want:     256,
		},
		{
			name:     "malformed environment preserves default",
			envValue: "invalid",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				t.Setenv("MAESTRO_TEMPORAL_STICKY_WORKFLOW_CACHE_SIZE", tt.envValue)
			}

			cfg := configFromArgs(t, tt.args...)

			if cfg.TemporalStickyWorkflowCacheSize != tt.want {
				t.Fatalf("TemporalStickyWorkflowCacheSize = %d, want %d", cfg.TemporalStickyWorkflowCacheSize, tt.want)
			}
		})
	}
}

func TestTemporalTaskPollerCount(t *testing.T) {
	tests := []struct {
		name     string
		envValue string
		args     []string
		want     int
	}{
		{
			name: "default",
			want: 2,
		},
		{
			name:     "environment",
			envValue: "30",
			want:     30,
		},
		{
			name:     "flag overrides environment",
			envValue: "30",
			args:     []string{"-temporal-task-poller-count=12"},
			want:     12,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != "" {
				t.Setenv("MAESTRO_TEMPORAL_TASK_POLLER_COUNT", tt.envValue)
			}

			cfg := configFromArgs(t, tt.args...)

			if cfg.TemporalTaskPollerCount != tt.want {
				t.Fatalf("TemporalTaskPollerCount = %d, want %d", cfg.TemporalTaskPollerCount, tt.want)
			}
		})
	}
}

func TestTemporalResourceTunerConfig(t *testing.T) {
	tests := []struct {
		name                    string
		targetMemoryEnv         string
		targetCPUEnv            string
		activityRampThrottleEnv string
		args                    []string
		wantTargetMemory        float64
		wantTargetCPU           float64
		wantActivityRamp        time.Duration
	}{
		{
			name:             "default",
			wantTargetMemory: 0.8,
			wantTargetCPU:    0.9,
			wantActivityRamp: 10 * time.Millisecond,
		},
		{
			name:                    "environment",
			targetMemoryEnv:         "0.7",
			targetCPUEnv:            "0.8",
			activityRampThrottleEnv: "25ms",
			wantTargetMemory:        0.7,
			wantTargetCPU:           0.8,
			wantActivityRamp:        25 * time.Millisecond,
		},
		{
			name:                    "flags override environment",
			targetMemoryEnv:         "0.7",
			targetCPUEnv:            "0.8",
			activityRampThrottleEnv: "25ms",
			args: []string{
				"-temporal-resource-tuner-target-memory=0.6",
				"-temporal-resource-tuner-target-cpu=0.75",
				"-temporal-resource-tuner-activity-ramp-throttle=10ms",
			},
			wantTargetMemory: 0.6,
			wantTargetCPU:    0.75,
			wantActivityRamp: 10 * time.Millisecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.targetMemoryEnv != "" {
				t.Setenv("MAESTRO_TEMPORAL_RESOURCE_TUNER_TARGET_MEMORY", tt.targetMemoryEnv)
			}
			if tt.targetCPUEnv != "" {
				t.Setenv("MAESTRO_TEMPORAL_RESOURCE_TUNER_TARGET_CPU", tt.targetCPUEnv)
			}
			if tt.activityRampThrottleEnv != "" {
				t.Setenv("MAESTRO_TEMPORAL_RESOURCE_TUNER_ACTIVITY_RAMP_THROTTLE", tt.activityRampThrottleEnv)
			}

			cfg := configFromArgs(t, tt.args...)

			if cfg.TemporalResourceTunerTargetMemory != tt.wantTargetMemory {
				t.Fatalf("TemporalResourceTunerTargetMemory = %f, want %f", cfg.TemporalResourceTunerTargetMemory, tt.wantTargetMemory)
			}
			if cfg.TemporalResourceTunerTargetCPU != tt.wantTargetCPU {
				t.Fatalf("TemporalResourceTunerTargetCPU = %f, want %f", cfg.TemporalResourceTunerTargetCPU, tt.wantTargetCPU)
			}
			if cfg.TemporalResourceTunerActivityRampThrottle != tt.wantActivityRamp {
				t.Fatalf("TemporalResourceTunerActivityRampThrottle = %s, want %s", cfg.TemporalResourceTunerActivityRampThrottle, tt.wantActivityRamp)
			}
		})
	}
}

func TestTemporalResourceTunerConfigRejectsMalformedEnvironment(t *testing.T) {
	tests := []struct {
		name      string
		envName   string
		wantError string
	}{
		{
			name:      "target memory",
			envName:   "MAESTRO_TEMPORAL_RESOURCE_TUNER_TARGET_MEMORY",
			wantError: "parse MAESTRO_TEMPORAL_RESOURCE_TUNER_TARGET_MEMORY",
		},
		{
			name:      "target CPU",
			envName:   "MAESTRO_TEMPORAL_RESOURCE_TUNER_TARGET_CPU",
			wantError: "parse MAESTRO_TEMPORAL_RESOURCE_TUNER_TARGET_CPU",
		},
		{
			name:      "activity ramp throttle",
			envName:   "MAESTRO_TEMPORAL_RESOURCE_TUNER_ACTIVITY_RAMP_THROTTLE",
			wantError: "parse MAESTRO_TEMPORAL_RESOURCE_TUNER_ACTIVITY_RAMP_THROTTLE",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.envName, "invalid")
			fs := flag.NewFlagSet(t.Name(), flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			cfg := NewConfigFromFlagSet(fs)

			err := FinalizeConfigFromFlagsAndEnv(cfg, fs)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("FinalizeConfigFromFlagsAndEnv() error = %v, want containing %q", err, tt.wantError)
			}
		})
	}
}

func TestGoMemoryLimitConfig(t *testing.T) {
	tests := []struct {
		name                string
		ratioEnv            string
		refreshIntervalEnv  string
		args                []string
		wantRatio           float64
		wantRefreshInterval time.Duration
	}{
		{
			name:                "default",
			wantRatio:           0,
			wantRefreshInterval: 0,
		},
		{
			name:                "environment",
			ratioEnv:            "0.7",
			refreshIntervalEnv:  "30s",
			wantRatio:           0.7,
			wantRefreshInterval: 30 * time.Second,
		},
		{
			name:               "flags override environment",
			ratioEnv:           "0.7",
			refreshIntervalEnv: "30s",
			args: []string{
				"-go-memory-limit-ratio=0.6",
				"-go-memory-limit-refresh-interval=15s",
			},
			wantRatio:           0.6,
			wantRefreshInterval: 15 * time.Second,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.ratioEnv != "" {
				t.Setenv("MAESTRO_GO_MEMORY_LIMIT_RATIO", tt.ratioEnv)
			}
			if tt.refreshIntervalEnv != "" {
				t.Setenv("MAESTRO_GO_MEMORY_LIMIT_REFRESH_INTERVAL", tt.refreshIntervalEnv)
			}

			cfg := configFromArgs(t, tt.args...)

			if cfg.GoMemoryLimitRatio != tt.wantRatio {
				t.Fatalf("GoMemoryLimitRatio = %f, want %f", cfg.GoMemoryLimitRatio, tt.wantRatio)
			}
			if cfg.GoMemoryLimitRefreshInterval != tt.wantRefreshInterval {
				t.Fatalf("GoMemoryLimitRefreshInterval = %s, want %s", cfg.GoMemoryLimitRefreshInterval, tt.wantRefreshInterval)
			}
		})
	}
}

func TestGoMemoryLimitConfigRejectsMalformedEnvironment(t *testing.T) {
	tests := []struct {
		name      string
		envName   string
		envValue  string
		wantError string
	}{
		{
			name:      "ratio",
			envName:   "MAESTRO_GO_MEMORY_LIMIT_RATIO",
			envValue:  "invalid",
			wantError: "parse MAESTRO_GO_MEMORY_LIMIT_RATIO",
		},
		{
			name:      "refresh interval",
			envName:   "MAESTRO_GO_MEMORY_LIMIT_REFRESH_INTERVAL",
			envValue:  "invalid",
			wantError: "parse MAESTRO_GO_MEMORY_LIMIT_REFRESH_INTERVAL",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(tt.envName, tt.envValue)
			fs := flag.NewFlagSet(t.Name(), flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			cfg := NewConfigFromFlagSet(fs)

			err := FinalizeConfigFromFlagsAndEnv(cfg, fs)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("FinalizeConfigFromFlagsAndEnv() error = %v, want containing %q", err, tt.wantError)
			}
		})
	}
}

func TestTenantReaperStaleAfterDaysDefault(t *testing.T) {
	cfg := configFromArgs(t)

	if cfg.TenantReaperStaleAfterDays != 14 {
		t.Fatalf("TenantReaperStaleAfterDays = %d, want 14", cfg.TenantReaperStaleAfterDays)
	}
}

func TestTenantReaperStaleAfterDaysFlagOverridesEnv(t *testing.T) {
	t.Setenv("MAESTRO_TENANT_REAPER_STALE_AFTER_DAYS", "30")

	cfg := configFromArgs(t, "-tenant-reaper-stale-after-days=7")

	if cfg.TenantReaperStaleAfterDays != 7 {
		t.Fatalf("TenantReaperStaleAfterDays = %d, want 7", cfg.TenantReaperStaleAfterDays)
	}
}

func TestTenantReaperIntervalHoursDefault(t *testing.T) {
	cfg := configFromArgs(t)

	if cfg.TenantReaperIntervalHours != 24 {
		t.Fatalf("TenantReaperIntervalHours = %d, want 24", cfg.TenantReaperIntervalHours)
	}
}

func TestTenantReaperIntervalHoursFlagOverridesEnv(t *testing.T) {
	t.Setenv("MAESTRO_TENANT_REAPER_INTERVAL_HOURS", "12")

	cfg := configFromArgs(t, "-tenant-reaper-interval-hours=6")

	if cfg.TenantReaperIntervalHours != 6 {
		t.Fatalf("TenantReaperIntervalHours = %d, want 6", cfg.TenantReaperIntervalHours)
	}
}

func TestSiteAdminGroupsConfiguration(t *testing.T) {
	t.Setenv("MAESTRO_SITE_ADMIN_GROUPS", "platform-admins, emergency-admins")

	cfg := configFromArgs(t)
	if cfg.SiteAdminGroups != "platform-admins, emergency-admins" {
		t.Fatalf("SiteAdminGroups = %q", cfg.SiteAdminGroups)
	}

	cfg = configFromArgs(t, "-site-admin-groups=override-admins")
	if cfg.SiteAdminGroups != "override-admins" {
		t.Fatalf("SiteAdminGroups = %q, want override-admins", cfg.SiteAdminGroups)
	}
}

func configFromArgs(t *testing.T, args ...string) *Config {
	t.Helper()

	fs := flag.NewFlagSet(t.Name(), flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	cfg := NewConfigFromFlagSet(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse config flags: %v", err)
	}
	if err := FinalizeConfigFromFlagsAndEnv(cfg, fs); err != nil {
		t.Fatalf("finalize config: %v", err)
	}
	return cfg
}
