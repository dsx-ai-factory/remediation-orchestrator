// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import (
	"reflect"
	"testing"
)

// The three roleIdentity fields are the role cache's primary key and all three
// are tagged json:"-", so they are invisible to any JSON comparison and have to
// be asserted field by field.
func TestCharacterizeRoleIdentityForTarget(t *testing.T) {
	if observedCallPathSeparator != " -> " {
		t.Fatalf("observedCallPathSeparator = %q, want %q", observedCallPathSeparator, " -> ")
	}

	carrier := func(args string) *CallTreeNode {
		return &CallTreeNode{FunctionName: "ssh.bash", CallEventData: []byte(args)}
	}
	leaf := func() *CallTreeNode {
		root := &CallTreeNode{FunctionName: "alpha_entry"}
		wrapper := &CallTreeNode{FunctionName: "beta_wrapper", Parent: root}
		return &CallTreeNode{FunctionName: "gamma_leaf", Parent: wrapper}
	}

	cases := []struct {
		name          string
		target        *CallTreeNode
		depth         int
		want          roleIdentity
		wantCacheable bool
	}{
		{
			name:          "call path keeps the nearest frames including the target",
			target:        leaf(),
			depth:         defaultCallPathDepth,
			want:          roleIdentity{FunctionName: "gamma_leaf", CallPath: "alpha_entry -> beta_wrapper -> gamma_leaf"},
			wantCacheable: true,
		},
		{
			name:          "depth truncates the call path from the root end",
			target:        leaf(),
			depth:         2,
			want:          roleIdentity{FunctionName: "gamma_leaf", CallPath: "beta_wrapper -> gamma_leaf"},
			wantCacheable: true,
		},
		{
			name:          "depth zero leaves no call path and is not cacheable",
			target:        leaf(),
			depth:         0,
			want:          roleIdentity{FunctionName: "gamma_leaf"},
			wantCacheable: false,
		},
		{
			name:          "command carriers carry the normalized subcommand",
			target:        carrier(`{"details":{"args":["host-one","systemctl restart Widget-Daemon"]}}`),
			depth:         defaultCallPathDepth,
			want:          roleIdentity{FunctionName: "ssh.bash", Subcommand: "systemctl restart widget-daemon", CallPath: "ssh.bash"},
			wantCacheable: true,
		},
		{
			name:          "a command carrier without a readable command is not cacheable",
			target:        carrier(`{"details":{"args":["host-one"]}}`),
			depth:         defaultCallPathDepth,
			want:          roleIdentity{FunctionName: "ssh.bash", CallPath: "ssh.bash"},
			wantCacheable: false,
		},
		{
			name:          "agent tool invocations are never cacheable",
			target:        &CallTreeNode{FunctionName: "agent.tool.alpha_probe"},
			depth:         defaultCallPathDepth,
			want:          roleIdentity{FunctionName: "agent.tool.alpha_probe", CallPath: "agent.tool.alpha_probe"},
			wantCacheable: false,
		},
		{
			name:          "only command carriers get a subcommand",
			target:        &CallTreeNode{FunctionName: "delta_run", CallEventData: []byte(`{"details":{"args":["host-one","systemctl restart widget-daemon"]}}`)},
			depth:         defaultCallPathDepth,
			want:          roleIdentity{FunctionName: "delta_run", CallPath: "delta_run"},
			wantCacheable: true,
		},
		{
			name:          "an unnamed call has no identity",
			target:        &CallTreeNode{},
			depth:         defaultCallPathDepth,
			want:          roleIdentity{},
			wantCacheable: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := roleIdentityForTarget(tc.target, tc.depth)
			if got.FunctionName != tc.want.FunctionName {
				t.Errorf("FunctionName = %q, want %q", got.FunctionName, tc.want.FunctionName)
			}
			if got.Subcommand != tc.want.Subcommand {
				t.Errorf("Subcommand = %q, want %q", got.Subcommand, tc.want.Subcommand)
			}
			if got.CallPath != tc.want.CallPath {
				t.Errorf("CallPath = %q, want %q", got.CallPath, tc.want.CallPath)
			}
			if got.cacheable() != tc.wantCacheable {
				t.Errorf("cacheable() = %v, want %v", got.cacheable(), tc.wantCacheable)
			}
		})
	}
}

func TestCharacterizeRoleIdentityForNode(t *testing.T) {
	cases := []struct {
		name string
		node CausalGraphNode
		want roleIdentity
	}{
		{
			name: "carrier nodes keep their stored subcommand",
			node: CausalGraphNode{Function: "ssh.bash", Subcommand: "systemctl restart widget-daemon", CallPath: "alpha_entry -> ssh.bash"},
			want: roleIdentity{FunctionName: "ssh.bash", Subcommand: "systemctl restart widget-daemon", CallPath: "alpha_entry -> ssh.bash"},
		},
		{
			name: "non-carrier nodes drop any stored subcommand",
			node: CausalGraphNode{Function: "delta_run", Subcommand: "systemctl restart widget-daemon", CallPath: "alpha_entry -> delta_run"},
			want: roleIdentity{FunctionName: "delta_run", CallPath: "alpha_entry -> delta_run"},
		},
		{
			name: "an unnamed node has no identity",
			node: CausalGraphNode{CallPath: "alpha_entry"},
			want: roleIdentity{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := roleIdentityForNode(tc.node); got != tc.want {
				t.Fatalf("roleIdentityForNode() = %+v, want %+v", got, tc.want)
			}
		})
	}

	// A node with no call path is unreachable from the cache even though it is
	// otherwise well formed, which is why an orphaned row is never served.
	if roleIdentityForNode(CausalGraphNode{Function: "delta_run"}).cacheable() {
		t.Error("a node with no call path was reported cacheable")
	}
}

func TestCharacterizeRoleIdentityIsAThreeFieldKey(t *testing.T) {
	base := newRoleIdentity("ssh.bash", "systemctl restart widget-daemon", "alpha_entry -> ssh.bash")
	variants := map[roleIdentity]string{
		base: "base",
		newRoleIdentity("ssh.reload", base.Subcommand, base.CallPath):                     "function differs",
		newRoleIdentity(base.FunctionName, "systemctl stop widget-daemon", base.CallPath): "subcommand differs",
		newRoleIdentity(base.FunctionName, base.Subcommand, "beta_entry -> ssh.bash"):     "call path differs",
	}
	if len(variants) != 4 {
		t.Fatalf("identities differing in one field collapsed to %d cache keys, want 4: %v", len(variants), variants)
	}
	if got := reflect.TypeOf(base).NumField(); got != 3 {
		t.Fatalf("roleIdentity has %d fields, want the 3 that form the cache key", got)
	}
}
