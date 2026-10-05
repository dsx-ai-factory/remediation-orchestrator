// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nicogrpc

import (
	"fmt"
	"math"
	"time"

	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// RetryPolicy configures Temporal retries for one NICo gRPC activity.
type RetryPolicy struct {
	// InitialInterval is the delay before the first retry. Zero uses Temporal's default.
	InitialInterval time.Duration
	// BackoffCoefficient multiplies the delay after each retry. Zero uses Temporal's default.
	BackoffCoefficient float64
	// MaximumInterval caps the delay between retries. Zero uses Temporal's default.
	MaximumInterval time.Duration
	// MaximumAttempts is the total number of activity attempts, including the initial attempt.
	MaximumAttempts int32
}

// NewRetryPolicy validates and constructs a bounded retry policy.
func NewRetryPolicy(
	maximumAttempts int64,
	initialInterval time.Duration,
	backoffCoefficient float64,
	maximumInterval time.Duration,
) (*RetryPolicy, error) {
	if maximumAttempts < 1 || maximumAttempts > math.MaxInt32 {
		return nil, fmt.Errorf("nico.grpc: retry maximum_attempts must be between one and %d; use retry_until_timeout for no attempt limit", math.MaxInt32)
	}
	if initialInterval < 0 {
		return nil, fmt.Errorf("nico.grpc: retry initial_interval cannot be negative")
	}
	if math.IsNaN(backoffCoefficient) || math.IsInf(backoffCoefficient, 0) || (backoffCoefficient != 0 && backoffCoefficient < 1) {
		return nil, fmt.Errorf("nico.grpc: retry backoff_coefficient must be zero or a finite value of at least one")
	}
	if maximumInterval < 0 {
		return nil, fmt.Errorf("nico.grpc: retry maximum_interval cannot be negative")
	}
	if initialInterval > 0 && maximumInterval > 0 && maximumInterval < initialInterval {
		return nil, fmt.Errorf("nico.grpc: retry maximum_interval cannot be less than initial_interval")
	}
	return &RetryPolicy{
		InitialInterval:    initialInterval,
		BackoffCoefficient: backoffCoefficient,
		MaximumInterval:    maximumInterval,
		MaximumAttempts:    int32(maximumAttempts),
	}, nil
}

// NewRetryPolicyForStarlark adapts NewRetryPolicy to the function signature
// required by scriptrt.MakeStarFn. The Starlark thread is required for binding
// and documentation generation, but retry policy construction does not use it.
func NewRetryPolicyForStarlark(
	_ *starlark.Thread,
	maximumAttempts int64,
	initialInterval time.Duration,
	backoffCoefficient float64,
	maximumInterval time.Duration,
) (*RetryPolicy, error) {
	return NewRetryPolicy(maximumAttempts, initialInterval, backoffCoefficient, maximumInterval)
}

// NewRetryPolicyFromStarlark converts a Starlark retry policy value.
func NewRetryPolicyFromStarlark(value starlark.Value) (*RetryPolicy, error) {
	if value == nil {
		return nil, fmt.Errorf("nico.grpc: retry policy value cannot be nil")
	}
	// None intentionally represents an omitted optional retry policy.
	if value == starlark.None {
		return nil, nil
	}

	converted, err := scriptrt.FromStarValue(value)
	if err != nil {
		return nil, fmt.Errorf("nico.grpc: convert retry policy: %w", err)
	}
	policy, ok := converted.(*RetryPolicy)
	if !ok {
		return nil, fmt.Errorf("nico.grpc: retry must be None or a policy from nico.grpc, got %s", value.Type())
	}
	return policy, nil
}

// AsTemporalPolicy converts the policy to Temporal's retry policy type.
func (p *RetryPolicy) AsTemporalPolicy() *temporal.RetryPolicy {
	return &temporal.RetryPolicy{
		InitialInterval:    p.InitialInterval,
		BackoffCoefficient: p.BackoffCoefficient,
		MaximumInterval:    p.MaximumInterval,
		MaximumAttempts:    p.MaximumAttempts,
	}
}

// Attrs exposes RetryPolicy to Starlark.
func (p *RetryPolicy) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"initial_interval":    scriptrt.MakeStarValue("Delay before the first retry.", p.InitialInterval),
		"backoff_coefficient": scriptrt.MakeStarValue("Multiplier applied to each retry delay.", p.BackoffCoefficient),
		"maximum_interval":    scriptrt.MakeStarValue("Maximum delay between retries.", p.MaximumInterval),
		"maximum_attempts":    scriptrt.MakeStarValue("Maximum activity attempts; one disables retries and zero is unlimited.", p.MaximumAttempts),
	}
}

// StarlarkRetryPolicyParam describes an optional retry policy parameter.
func StarlarkRetryPolicyParam() scriptrt.Param {
	return scriptrt.Param{
		Name:     "retry",
		Doc:      "Temporal activity retry policy. None uses nico.grpc.no_retry.",
		Optional: true,
		Default:  starlark.None,
	}
}
