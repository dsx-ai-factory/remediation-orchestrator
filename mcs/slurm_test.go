// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

// numberedNodes pads to width digits, as the expansion pads to its wider bound.
func numberedNodes(prefix string, start, end, width int) []string {
	names := make([]string, 0, end-start+1)
	for i := start; i <= end; i++ {
		names = append(names, fmt.Sprintf("%s%0*d", prefix, width, i))
	}
	return names
}

func TestExpandSlurmHostlistCapsTotalNames(t *testing.T) {
	maxInt := strconv.Itoa(math.MaxInt)
	tests := []struct {
		name     string
		hostlist string
		want     []string
	}{
		{name: "range ending at MaxInt", hostlist: "n[" + maxInt + "-" + maxInt + "]", want: []string{"n" + maxInt}},
		{name: "exactly the cap", hostlist: "n[1-65536]", want: numberedNodes("n", 1, 65536, 5)},
		{name: "literal after full range", hostlist: "n[1-65536],extra"},
		{name: "literal inside full bracket", hostlist: "n[1-65536,extra]"},
		{name: "malformed range after full bracket", hostlist: "n[1-65536,bad-range]"},

		{
			name:     "small ranges expand",
			hostlist: "n[1-3,7],m5",
			want:     []string{"n1", "n2", "n3", "n7", "m5"},
		},
		{
			name:     "range larger than the cap stays literal",
			hostlist: "n[1-100000]",
			want:     []string{"n1-100000"},
		},
		{
			name:     "range that would pass the cap within one bracket stays literal",
			hostlist: "n[1-60000,1-60000]",
			want:     append(numberedNodes("n", 1, 60000, 5), "n1-60000"),
		},
		{
			name:     "range that would pass the cap across parts stays literal",
			hostlist: "a[1-60000],b[1-60000]",
			want:     append(numberedNodes("a", 1, 60000, 5), "b1-60000"),
		},
		{
			name:     "range at the largest integer stays literal",
			hostlist: "n[0-9223372036854775807]",
			want:     []string{"n0-9223372036854775807"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mcs.ExpandSlurmHostlist(tt.hostlist)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("ExpandSlurmHostlist(%q) returned %d names, want %d; first %v, last %v",
					tt.hostlist, len(got), len(tt.want), firstNames(got), lastNames(got))
			}
		})
	}
}

func firstNames(names []string) []string { return names[:min(len(names), 3)] }

func lastNames(names []string) []string { return names[max(len(names)-3, 0):] }
