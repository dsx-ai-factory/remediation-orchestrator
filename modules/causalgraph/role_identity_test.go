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

import "testing"

func TestObservedCallPathUsesNearestThreeFrames(t *testing.T) {
	root := &CallTreeNode{FunctionName: "breakfix"}
	diagnose := &CallTreeNode{FunctionName: "diagnose", Parent: root}
	runbook := &CallTreeNode{FunctionName: "runbook", Parent: diagnose}
	fix := &CallTreeNode{FunctionName: "fix", Parent: runbook}

	got := observedCallPath(fix, defaultCallPathDepth)
	want := "diagnose -> runbook -> fix"
	if got != want {
		t.Fatalf("observedCallPath() = %q, want %q", got, want)
	}
}

func TestCacheKeyForTargetIncludesPrivateFunctionsAndCallPath(t *testing.T) {
	parent := &CallTreeNode{FunctionName: "aggregate_results"}
	target := &CallTreeNode{FunctionName: "_fetch_one_result", Parent: parent}

	identity := roleIdentityForTarget(target, defaultCallPathDepth)
	if !identity.cacheable() {
		t.Fatal("roleIdentityForTarget() marked private function uncacheable")
	}
	if identity.FunctionName != "_fetch_one_result" || identity.CallPath != "aggregate_results -> _fetch_one_result" {
		t.Fatalf("roleIdentityForTarget() = %+v", identity)
	}
}

func TestCacheKeyForTargetUsesStableCarrierSubcommand(t *testing.T) {
	target := &CallTreeNode{
		FunctionName:  "ssh.bash",
		CallEventData: []byte(`{"details":{"args":["node-a","sudo systemctl restart slurmd"]}}`),
	}

	identity := roleIdentityForTarget(target, defaultCallPathDepth)
	if !identity.cacheable() {
		t.Fatal("roleIdentityForTarget() marked stable carrier command uncacheable")
	}
	if identity.Subcommand != "sudo systemctl restart slurmd" || identity.CallPath != "ssh.bash" {
		t.Fatalf("roleIdentityForTarget() = %+v", identity)
	}
}

func TestSiblingFunctionNames(t *testing.T) {
	parent := &CallTreeNode{FunctionName: "entry"}
	first := &CallTreeNode{FunctionName: "diagnose", Parent: parent}
	second := &CallTreeNode{FunctionName: "repair", Parent: parent}
	third := &CallTreeNode{FunctionName: "validate", Parent: parent}
	parent.Children = []*CallTreeNode{first, second, third}

	if got := previousSiblingFunctionName(second); got != "diagnose" {
		t.Fatalf("previousSiblingFunctionName() = %q, want diagnose", got)
	}
	if got := nextSiblingFunctionName(second); got != "validate" {
		t.Fatalf("nextSiblingFunctionName() = %q, want validate", got)
	}
}
