// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
)

// TestWithSkipIndexing verifies the WithSkipIndexing option function.
func TestWithSkipIndexing(t *testing.T) {
	tests := []struct {
		name     string
		skip     bool
		expected bool
	}{
		{
			name:     "WithSkipIndexing(true) sets SkipIndexing to true",
			skip:     true,
			expected: true,
		},
		{
			name:     "WithSkipIndexing(false) sets SkipIndexing to false",
			skip:     false,
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var opts core.ExecuteWorkflowOptions
			core.WithSkipIndexing(tt.skip)(&opts)

			if opts.SkipIndexing != tt.expected {
				t.Errorf("expected SkipIndexing=%v, got %v", tt.expected, opts.SkipIndexing)
			}
		})
	}
}

// TestScriptWorkflowArgsSkipIndexing verifies that SkipIndexing can be set on ScriptWorkflowArgs.
func TestScriptWorkflowArgsSkipIndexing(t *testing.T) {
	t.Run("SkipIndexing false by default", func(t *testing.T) {
		args := &core.ScriptWorkflowArgs{}
		if args.SkipIndexing != false {
			t.Errorf("expected SkipIndexing to be false by default, got %v", args.SkipIndexing)
		}
	})

	t.Run("SkipIndexing can be set to true", func(t *testing.T) {
		args := &core.ScriptWorkflowArgs{
			SkipIndexing: true,
		}
		if !args.SkipIndexing {
			t.Error("expected SkipIndexing to be true")
		}
	})

	t.Run("SkipIndexing can be set to false", func(t *testing.T) {
		args := &core.ScriptWorkflowArgs{
			SkipIndexing: false,
		}
		if args.SkipIndexing {
			t.Error("expected SkipIndexing to be false")
		}
	})
}

// TestExecuteWorkflowOptionsSkipIndexing verifies that SkipIndexing propagates through ExecuteWorkflowOptions.
func TestExecuteWorkflowOptionsSkipIndexing(t *testing.T) {
	t.Run("SkipIndexing false by default", func(t *testing.T) {
		opts := core.ExecuteWorkflowOptions{}
		if opts.SkipIndexing != false {
			t.Errorf("expected SkipIndexing to be false by default, got %v", opts.SkipIndexing)
		}
	})

	t.Run("WithSkipIndexing sets the value", func(t *testing.T) {
		opts := core.ExecuteWorkflowOptions{}
		core.WithSkipIndexing(true)(&opts)

		if opts.SkipIndexing != true {
			t.Errorf("expected SkipIndexing=true, got %v", opts.SkipIndexing)
		}
	})

	t.Run("Multiple options - last wins", func(t *testing.T) {
		opts := core.ExecuteWorkflowOptions{}
		core.WithSkipIndexing(false)(&opts)
		core.WithSkipIndexing(true)(&opts)

		if opts.SkipIndexing != true {
			t.Errorf("expected SkipIndexing=true (last applied), got %v", opts.SkipIndexing)
		}
	})
}
