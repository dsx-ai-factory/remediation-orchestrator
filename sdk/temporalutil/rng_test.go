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
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestTemporalRNG_Shuffle(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	defer env.AssertExpectations(t)

	var shuffled []int

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		// Create a slice to shuffle
		items := []int{1, 2, 3, 4, 5}

		// Use TemporalRNG to shuffle
		rng := NewTemporalRandomNumberGenerator(ctx)
		rng.Shuffle(len(items), func(i, j int) {
			items[i], items[j] = items[j], items[i]
		})

		shuffled = items
		return nil
	})

	// Verify that we still have all the same elements
	if len(shuffled) != 5 {
		t.Errorf("Expected 5 elements, got %d", len(shuffled))
	}

	// Check that all original elements are present
	found := make(map[int]bool)
	for _, item := range shuffled {
		found[item] = true
	}

	for i := 1; i <= 5; i++ {
		if !found[i] {
			t.Errorf("Missing element %d after shuffle", i)
		}
	}
}
