// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
)

func TestRunStopsAfterContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := run(ctx, slogt.New(t), config{listenAddress: "127.0.0.1:0"})
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}
}

func TestRunRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name      string
		config    config
		wantError string
	}{
		{
			name:      "invalid listen address",
			config:    config{listenAddress: "not a valid address"},
			wantError: "listen on",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := run(t.Context(), slogt.New(t), test.config)
			if err == nil {
				t.Fatal("run() error = nil, want an error")
			}
			if !strings.Contains(err.Error(), test.wantError) {
				t.Errorf("run() error = %q, want it to contain %q", err, test.wantError)
			}
		})
	}
}
