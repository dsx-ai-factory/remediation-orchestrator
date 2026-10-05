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
	"context"
	"testing"

	"go.temporal.io/sdk/client"
)

func TestSetDefaultTemporalNamespace(t *testing.T) {
	t.Cleanup(func() { SetDefaultTemporalNamespace("") })

	tests := []struct {
		name string
		set  string
		want string
	}{
		{name: "non-empty sets the package fallback", set: "maestro", want: "maestro"},
		{name: "empty resets to SDK default", set: "", want: client.DefaultNamespace},
		{name: "second call overwrites previous", set: "other", want: "other"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetDefaultTemporalNamespace(tt.set)
			if got := defaultTemporalNamespace; got != tt.want {
				t.Errorf("defaultTemporalNamespace = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveTemporalNamespace(t *testing.T) {
	t.Cleanup(func() { SetDefaultTemporalNamespace("") })

	tests := []struct {
		name       string
		configured string // value passed to SetDefaultTemporalNamespace before the call
		passed     string // value passed to resolveTemporalNamespace
		want       string
	}{
		{
			name:       "explicit namespace wins over configured default",
			configured: "maestro",
			passed:     "explicit",
			want:       "explicit",
		},
		{
			name:       "empty input falls back to configured default",
			configured: "maestro",
			passed:     "",
			want:       "maestro",
		},
		{
			name:       "empty input with no configured default falls back to SDK default",
			configured: "",
			passed:     "",
			want:       client.DefaultNamespace,
		},
		{
			name:       "explicit namespace wins even when no default configured",
			configured: "",
			passed:     "explicit",
			want:       "explicit",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetDefaultTemporalNamespace(tt.configured)
			got := resolveTemporalNamespace(context.Background(), tt.passed)
			if got != tt.want {
				t.Errorf("resolveTemporalNamespace(ctx, %q) = %q, want %q", tt.passed, got, tt.want)
			}
		})
	}
}
