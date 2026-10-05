// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"math/rand"

	"go.temporal.io/sdk/workflow"
)

// RNG provides an interface for randomization that can be mocked in tests
type RNG interface {
	Shuffle(n int, swap func(i, j int))
}

// TemporalRNG provides deterministic randomization for Temporal workflows
// using workflow time as the seed to ensure deterministic behavior across replays
type TemporalRNG struct {
	ctx workflow.Context
}

// NewTemporalRandomNumberGenerator creates a new TemporalRNG instance for use in Temporal workflows
func NewTemporalRandomNumberGenerator(ctx workflow.Context) *TemporalRNG {
	return &TemporalRNG{ctx: ctx}
}

// Shuffle implements the RNG interface using workflow time for deterministic randomization
func (t *TemporalRNG) Shuffle(n int, swap func(i, j int)) {
	// Use workflow time for deterministic randomization across replays
	seed := workflow.Now(t.ctx).UnixNano()
	r := rand.New(rand.NewSource(seed))
	r.Shuffle(n, swap)
}
