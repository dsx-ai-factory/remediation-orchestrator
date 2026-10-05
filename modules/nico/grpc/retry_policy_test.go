// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nicogrpc_test

import (
	"io"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/grpc"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestNewRetryPolicy(t *testing.T) {
	policy, err := nicogrpc.NewRetryPolicy(4, 2*time.Second, 1.5, 30*time.Second)
	if err != nil {
		t.Fatalf("NewRetryPolicy() error = %v", err)
	}
	if policy.MaximumAttempts != 4 {
		t.Errorf("MaximumAttempts = %d, expected 4", policy.MaximumAttempts)
	}
	if policy.InitialInterval != 2*time.Second {
		t.Errorf("InitialInterval = %s, expected 2s", policy.InitialInterval)
	}
	if policy.BackoffCoefficient != 1.5 {
		t.Errorf("BackoffCoefficient = %f, expected 1.5", policy.BackoffCoefficient)
	}
	if policy.MaximumInterval != 30*time.Second {
		t.Errorf("MaximumInterval = %s, expected 30s", policy.MaximumInterval)
	}
}

func TestNewRetryPolicyAcceptsTemporalDefaults(t *testing.T) {
	policy, err := nicogrpc.NewRetryPolicy(1, 0, 0, 0)
	if err != nil {
		t.Fatalf("NewRetryPolicy() error = %v", err)
	}
	if policy.MaximumAttempts != 1 || policy.InitialInterval != 0 || policy.BackoffCoefficient != 0 || policy.MaximumInterval != 0 {
		t.Errorf("NewRetryPolicy() = %+v, expected one attempt with Temporal interval defaults", policy)
	}
}

func TestNewRetryPolicyRejectsInvalidValues(t *testing.T) {
	tests := map[string]struct {
		maximumAttempts    int64
		initialInterval    time.Duration
		backoffCoefficient float64
		maximumInterval    time.Duration
		wantError          string
	}{
		"zero attempts": {
			maximumAttempts: 0,
			wantError:       "use retry_until_timeout",
		},
		"negative attempts": {
			maximumAttempts: -1,
			wantError:       "maximum_attempts",
		},
		"attempts overflow": {
			maximumAttempts: int64(math.MaxInt32) + 1,
			wantError:       "maximum_attempts",
		},
		"negative initial interval": {
			maximumAttempts: 1,
			initialInterval: -time.Second,
			wantError:       "initial_interval",
		},
		"backoff below one": {
			maximumAttempts:    2,
			backoffCoefficient: 0.5,
			wantError:          "backoff_coefficient",
		},
		"NaN backoff": {
			maximumAttempts:    2,
			backoffCoefficient: math.NaN(),
			wantError:          "backoff_coefficient",
		},
		"infinite backoff": {
			maximumAttempts:    2,
			backoffCoefficient: math.Inf(1),
			wantError:          "backoff_coefficient",
		},
		"negative maximum interval": {
			maximumAttempts: 2,
			maximumInterval: -time.Second,
			wantError:       "maximum_interval",
		},
		"maximum interval below initial interval": {
			maximumAttempts: 2,
			initialInterval: 2 * time.Second,
			maximumInterval: time.Second,
			wantError:       "maximum_interval cannot be less than initial_interval",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := nicogrpc.NewRetryPolicy(
				test.maximumAttempts,
				test.initialInterval,
				test.backoffCoefficient,
				test.maximumInterval,
			)
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("NewRetryPolicy() error = %v, expected error containing %q", err, test.wantError)
			}
		})
	}
}

func TestNewRetryPolicyFromStarlark(t *testing.T) {
	policy, err := nicogrpc.NewRetryPolicy(4, 2*time.Second, 1.5, 30*time.Second)
	if err != nil {
		t.Fatalf("NewRetryPolicy() error = %v", err)
	}
	module, err := nico.NewModule(&nico.ModuleConfig{
		DisableNICoREST:     true,
		AdminGRPCAuthority:  "nico.example.test",
		AdminClientCertPath: "/run/secrets/client.crt",
		AdminClientKeyPath:  "/run/secrets/client.key",
		AdminRootCAPath:     "/run/secrets/ca.crt",
		DataHalls: []nico.DataHallConfig{{
			Cluster:       "test-hall",
			AdminGRPCAddr: "nico.example.test:443",
		}},
	}, workertest.NewRecordingWorker())
	if err != nil {
		t.Fatalf("nico.NewModule() error = %v", err)
	}
	t.Cleanup(func() {
		if closeErr := module.Close(); closeErr != nil {
			t.Errorf("nico.Close() error = %v", closeErr)
		}
	})
	runtime := scriptrt.NewRuntimeWithModules(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		scriptrt.NewModules(scriptrt.WithModule("nico", module)),
	)
	value, err := scriptrt.MakeStarValue("test retry policy", policy).ToStarValue(runtime, "retry")
	if err != nil {
		t.Fatalf("ToStarValue() error = %v", err)
	}

	converted, err := nicogrpc.NewRetryPolicyFromStarlark(value)
	if err != nil {
		t.Fatalf("NewRetryPolicyFromStarlark() error = %v", err)
	}
	if converted != policy {
		t.Errorf("NewRetryPolicyFromStarlark() = %p, expected %p", converted, policy)
	}

	converted, err = nicogrpc.NewRetryPolicyFromStarlark(starlark.None)
	if err != nil || converted != nil {
		t.Errorf("NewRetryPolicyFromStarlark(None) = (%+v, %v), expected (nil, nil)", converted, err)
	}

	_, err = nicogrpc.NewRetryPolicyFromStarlark(nil)
	if err == nil || !strings.Contains(err.Error(), "cannot be nil") {
		t.Errorf("NewRetryPolicyFromStarlark(nil) error = %v, expected nil-value error", err)
	}

	_, err = nicogrpc.NewRetryPolicyFromStarlark(starlark.String("invalid"))
	if err == nil || !strings.Contains(err.Error(), "policy from nico.grpc") {
		t.Errorf("NewRetryPolicyFromStarlark(invalid) error = %v, expected type error", err)
	}
}

func TestRetryPolicyAsTemporalPolicy(t *testing.T) {
	policy := &nicogrpc.RetryPolicy{
		InitialInterval:    2 * time.Second,
		BackoffCoefficient: 1.5,
		MaximumInterval:    30 * time.Second,
		MaximumAttempts:    4,
	}

	temporalPolicy := policy.AsTemporalPolicy()
	if temporalPolicy.InitialInterval != policy.InitialInterval ||
		temporalPolicy.BackoffCoefficient != policy.BackoffCoefficient ||
		temporalPolicy.MaximumInterval != policy.MaximumInterval ||
		temporalPolicy.MaximumAttempts != policy.MaximumAttempts {
		t.Fatalf("AsTemporalPolicy() = %+v, expected fields from %+v", temporalPolicy, policy)
	}

	temporalPolicy.MaximumAttempts = 10
	if policy.MaximumAttempts != 4 {
		t.Errorf("mutating Temporal policy changed RetryPolicy.MaximumAttempts to %d", policy.MaximumAttempts)
	}
}

func TestStarlarkRetryPolicyParam(t *testing.T) {
	param := nicogrpc.StarlarkRetryPolicyParam()
	if param.Name != "retry" {
		t.Errorf("Name = %q, expected retry", param.Name)
	}
	if !param.Optional {
		t.Errorf("Optional = false, expected true")
	}
	if param.Default != starlark.None {
		t.Errorf("Default = %v, expected None", param.Default)
	}
}
