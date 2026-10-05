// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import "testing"

func TestTruncateNodeUID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		uid  string
		want string
	}{
		{name: "long uid truncated", uid: "1234567890", want: "12345678"},
		{name: "short uid unchanged", uid: "1234", want: "1234"},
		{name: "exactly eight chars", uid: "12345678", want: "12345678"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := truncateNodeUID(tt.uid); got != tt.want {
				t.Fatalf("truncateNodeUID(%q) = %q, want %q", tt.uid, got, tt.want)
			}
		})
	}
}

func TestNodeInstancesFromNodes_SkipsEmptyUID(t *testing.T) {
	t.Parallel()

	instances := nodeInstancesFromNodes([]*Node{
		{UID: "uid-1", Name: "worker-1"},
		{UID: "", Name: "worker-2"},
		nil,
		{UID: "uid-3", Name: "worker-3"},
	})
	if len(instances) != 2 {
		t.Fatalf("len(instances) = %d, want 2", len(instances))
	}
	if instances[0].UID != "uid-1" || instances[0].Name != "worker-1" {
		t.Fatalf("instances[0] = %+v, want worker-1", instances[0])
	}
	if instances[1].UID != "uid-3" || instances[1].Name != "worker-3" {
		t.Fatalf("instances[1] = %+v, want worker-3", instances[1])
	}
}
