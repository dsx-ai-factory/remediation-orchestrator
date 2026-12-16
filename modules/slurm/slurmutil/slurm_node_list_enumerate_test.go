// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurmutil

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEnumerateNodeListEmptyItems(t *testing.T) {
	t.Parallel()
	for _, input := range []string{",n12", "n12,", "n12,,", "n12,\u00a0,", "n[,12]", "n[12,]", "n[12,,]", "n[12,\u0085]", "n[1,][2]"} {
		seq, err := EnumerateNodeList(input)
		if err != nil {
			t.Fatalf("default parsing %q: %v", input, err)
		}
		if got := slices.Collect(seq); !slices.Equal(got, []string{"n12"}) {
			t.Errorf("default parsing %q = %v, want [n12]", input, got)
		}
		if _, err := EnumerateNodeList(input, RejectEmptyItems); err == nil {
			t.Errorf("accepted empty item in %q", input)
		}
	}
}

func TestEnumerateNodelist(t *testing.T) {
	type testCase struct {
		name      string
		input     string
		want      []string
		expectErr bool
	}

	tests := []testCase{
		{
			name:  "empty nodelist",
			input: "",
			want:  []string{},
		},
		{
			name:  "comma-separated literals",
			input: "node0,node1,node2",
			want:  []string{"node0", "node1", "node2"},
		},
		{
			name:  "single range",
			input: "node[0-3]",
			want:  []string{"node0", "node1", "node2", "node3"},
		},
		{
			name:  "comma-separated literals and ranges",
			input: "node0,node1,node[10-12]",
			want:  []string{"node0", "node1", "node10", "node11", "node12"},
		},
		{
			name:      "too many closing brackets",
			input:     "node,node[10-99]]",
			expectErr: true,
		},
		{
			name:      "too many opening brackets",
			input:     "node,node[10-[20-99]",
			expectErr: true,
		},
		{
			name:  "leading zeros",
			input: "node[001-003]",
			want:  []string{"node001", "node002", "node003"},
		},
		{
			name:  "ranges with different number of digits are okay",
			input: "node[0-10]",
			want:  []string{"node0", "node1", "node2", "node3", "node4", "node5", "node6", "node7", "node8", "node9", "node10"},
		},
		{
			name:      "but not if there are leading zeros",
			input:     "node[00-100]",
			expectErr: true,
		},
		{
			name:  "singe range with one-off value",
			input: "linux[00-02,128]",
			want:  []string{"linux00", "linux01", "linux02", "linux128"},
		},
		{
			name:  "single range with one-off value and multiple one-off values",
			input: "linux[0-2,128,130-132]",
			want:  []string{"linux0", "linux1", "linux2", "linux128", "linux130", "linux131", "linux132"},
		},
		{
			name:  "single range with multiple one-off values",
			input: "lx[15,18,32-33]",
			want:  []string{"lx15", "lx18", "lx32", "lx33"},
		},
		{
			name:      "multiple ranges",
			input:     "rack[0-1]_blade[0-2]",
			want:      []string{"rack0_blade0", "rack0_blade1", "rack0_blade2", "rack1_blade0", "rack1_blade1", "rack1_blade2"},
			expectErr: false,
		},
		{
			name: "a real world example",
			// this is an actual block pattern found in OCI-HSG
			input: "nvl72002-T[02-04,06-07,13-14,16-17],fake[00041-00047]",
			want: []string{
				"nvl72002-T02", "nvl72002-T03", "nvl72002-T04", "nvl72002-T06", "nvl72002-T07", "nvl72002-T13", "nvl72002-T14", "nvl72002-T16", "nvl72002-T17",
				"fake00041", "fake00042", "fake00043", "fake00044", "fake00045", "fake00046", "fake00047",
			},
		},
		{
			name:  "bare bracket expression with no prefix",
			input: "[0000-0003]",
			want:  []string{"0000", "0001", "0002", "0003"},
		},
		{
			name:      "nested ranges",
			input:     "node[0-[8-10]]",
			expectErr: true,
		},
		{
			name:      "unbalanced ranges 1",
			input:     "node[0-3",
			expectErr: true,
		},
		{
			name:      "unbalanced ranges 2",
			input:     "node[0-3]]",
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodeIter, err := EnumerateNodeList(tc.input)
			if tc.expectErr {
				assert.Error(t, err)
				return
			} else {
				assert.NoError(t, err)
			}

			assert.NotNil(t, nodeIter)

			result := make([]string, 0, len(tc.want))
			for n := range nodeIter {
				result = append(result, n)
			}

			if !assert.Equal(t, tc.want, result) {
				t.Errorf("EnumerateNodelist(%s) = %v, want %v", tc.input, result, tc.want)
			}
		})
	}
}
