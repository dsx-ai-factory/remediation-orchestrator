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

func TestTruncStr(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		max      int
		want     string
	}{
		{name: "no truncation", in: "hello", max: 10, want: "hello"},
		{name: "utf8 boundary", in: "héllo", max: 4, want: "h..."},
		{name: "tiny limit", in: "hello", max: 2, want: "..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := truncStr(tc.in, tc.max); got != tc.want {
				t.Fatalf("truncStr() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTruncMiddleStr(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		max      int
		want     string
	}{
		{name: "no truncation", in: "hello", max: 10, want: "hello"},
		{name: "keeps head and tail", in: "0123456789abcdefghijklmnopqrstuvwxyz", max: 25, want: "0123\n... omitted ...\nwxyz"},
		{name: "tiny limit", in: "0123456789abcdef", max: 5, want: "01..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := truncMiddleStr(tc.in, tc.max); got != tc.want {
				t.Fatalf("truncMiddleStr() = %q, want %q", got, tc.want)
			}
		})
	}
}
