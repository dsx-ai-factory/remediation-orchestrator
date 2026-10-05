// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasm

import (
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/signalstore"
)

func TestModuleFileSourceSpecs(t *testing.T) {
	t.Parallel()

	m := &module{name: "jirasm_test"}

	specs := m.FileSourceSpecs()
	if len(specs) != 1 {
		t.Fatalf("got %d file source specs, want 1", len(specs))
	}
	if specs[0].Name != "jirasm_test" {
		t.Fatalf("file source spec name = %q, want jirasm_test", specs[0].Name)
	}
	if specs[0].Source != m {
		t.Fatal("file source spec source differed from module")
	}
}

func TestBuildRequests(t *testing.T) {
	for _, testcase := range []struct {
		name                  string
		have                  []signalstore.Signal
		maxClauses, maxIssues int
		want                  []map[string]map[int][]int
	}{
		{
			name: "independent clauses -> 1 request",
			have: []signalstore.Signal{
				makeSignal(t, "clause1", 100),
				makeSignal(t, "clause2", 101),
				makeSignal(t, "clause3", 102),
				makeSignal(t, "clause4", 103),
				makeSignal(t, "clause5", 104),
			},
			want: []map[string]map[int][]int{
				{"clause1": {100: {0}}, "clause2": {101: {1}}, "clause3": {102: {2}}, "clause4": {103: {3}}, "clause5": {104: {4}}},
			},
		},
		{
			name: "limiting clauses -> 3 requests",
			have: []signalstore.Signal{
				makeSignal(t, "clause1", 100),
				makeSignal(t, "clause2", 101),
				makeSignal(t, "clause3", 102),
				makeSignal(t, "clause4", 103),
				makeSignal(t, "clause5", 104),
			},
			maxClauses: 2,
			want: []map[string]map[int][]int{
				{"clause1": {100: {0}}, "clause2": {101: {1}}},
				{"clause3": {102: {2}}, "clause4": {103: {3}}},
				{"clause5": {104: {4}}},
			},
		},
		{
			name: "limiting issues -> 3 requests",
			have: []signalstore.Signal{
				makeSignal(t, "clause1", 100),
				makeSignal(t, "clause2", 101),
				makeSignal(t, "clause3", 102),
				makeSignal(t, "clause4", 103),
				makeSignal(t, "clause5", 104),
			},
			maxIssues: 2,
			want: []map[string]map[int][]int{
				{"clause1": {100: {0}}, "clause2": {101: {1}}},
				{"clause3": {102: {2}}, "clause4": {103: {3}}},
				{"clause5": {104: {4}}},
			},
		},
		{
			name: "duplicated clauses -> 2 requests",
			have: []signalstore.Signal{
				makeSignal(t, "clause1", 100),
				makeSignal(t, "clause2", 101),
				makeSignal(t, "clause1", 102),
				makeSignal(t, "clause3", 103),
				makeSignal(t, "clause2", 104),
			},
			maxClauses: 2,
			want: []map[string]map[int][]int{
				{"clause1": {100: {0}, 102: {2}}, "clause2": {101: {1}, 104: {4}}},
				{"clause3": {103: {3}}},
			},
		},
		{
			name: "duplicated issues, limited clauses -> 3 requests",
			have: []signalstore.Signal{
				makeSignal(t, "clause1", 100),
				makeSignal(t, "clause2", 101),
				makeSignal(t, "clause3", 100),
				makeSignal(t, "clause4", 101),
				makeSignal(t, "clause5", 100),
			},
			maxClauses: 2,
			want: []map[string]map[int][]int{
				{"clause1": {100: {0}}, "clause2": {101: {1}}},
				{"clause3": {100: {2}}, "clause4": {101: {3}}},
				{"clause5": {100: {4}}},
			},
		},
		{
			name: "duplicated issues, limited issues -> 2 requests",
			have: []signalstore.Signal{
				makeSignal(t, "clause1", 100),
				makeSignal(t, "clause2", 101),
				makeSignal(t, "clause3", 100),
				makeSignal(t, "clause4", 101),
				makeSignal(t, "clause5", 102),
			},
			maxIssues: 2,
			want: []map[string]map[int][]int{
				{"clause1": {100: {0}}, "clause2": {101: {1}}, "clause3": {100: {2}}, "clause4": {101: {3}}},
				{"clause5": {102: {4}}},
			},
		},
		{
			name: "duplicated clauses & issues, limited issues -> 2 requests",
			have: []signalstore.Signal{
				makeSignal(t, "clause1", 100),
				makeSignal(t, "clause1", 101),
				makeSignal(t, "clause1", 100),
				makeSignal(t, "clause2", 101),
				makeSignal(t, "clause2", 102),
			},
			maxIssues: 2,
			want: []map[string]map[int][]int{
				{"clause1": {100: {0, 2}, 101: {1}}, "clause2": {101: {3}}},
				{"clause2": {102: {4}}},
			},
		},
	} {
		t.Run(testcase.name, func(t *testing.T) {
			maxClauses := 5
			if testcase.maxClauses != 0 {
				maxClauses = testcase.maxClauses
			}
			maxIssues := 5
			if testcase.maxIssues != 0 {
				maxIssues = testcase.maxIssues
			}
			got := buildRequests(testcase.have, maxClauses, maxIssues)
			if !reflect.DeepEqual(got, testcase.want) {
				t.Errorf("expected %v, got %#v", testcase.want, got)
			}
		})
	}
}

func makeSignal(t *testing.T, clause string, issueID int) signalstore.Signal {
	t.Helper()
	return signalstore.Signal{
		Metadata: map[string]any{
			"clause":  clause,
			"issueID": issueID,
		},
	}
}
