// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package teleport

import (
	"maps"
	"testing"
)

func TestMergeLabels(t *testing.T) {
	tests := []struct {
		name       string
		configured map[string]string
		caller     map[string]string
		want       map[string]string
	}{
		{
			name: "both empty",
			want: map[string]string{},
		},
		{
			name:   "empty config passes caller labels through",
			caller: map[string]string{"cluster": "nb-hel-001"},
			want:   map[string]string{"cluster": "nb-hel-001"},
		},
		{
			name:       "configured labels applied when caller passes none",
			configured: map[string]string{"teleport.example.com/slurm-cluster": "cluster01"},
			want:       map[string]string{"teleport.example.com/slurm-cluster": "cluster01"},
		},
		{
			name:       "disjoint keys union",
			configured: map[string]string{"teleport.example.com/slurm-cluster": "cluster01"},
			caller:     map[string]string{"node-type": "gpu"},
			want: map[string]string{
				"teleport.example.com/slurm-cluster": "cluster01",
				"node-type":                          "gpu",
			},
		},
		{
			name:       "configured value wins on key conflict",
			configured: map[string]string{"cluster": "tenant-scope"},
			caller:     map[string]string{"cluster": "other-cluster"},
			want:       map[string]string{"cluster": "tenant-scope"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mergeLabels(tt.configured, tt.caller)
			if !maps.Equal(got, tt.want) {
				t.Errorf("mergeLabels() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMergeLabelsDoesNotMutateCaller(t *testing.T) {
	caller := map[string]string{"cluster": "other-cluster"}
	mergeLabels(map[string]string{"cluster": "tenant-scope"}, caller)
	if caller["cluster"] != "other-cluster" {
		t.Errorf("caller map was mutated: %v", caller)
	}
}
