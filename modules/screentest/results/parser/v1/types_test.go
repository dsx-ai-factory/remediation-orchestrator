// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"testing"
)

func TestKnownTestNamesSortedByLength(t *testing.T) {
	// KnownTestNames must be sorted by length (longest first) to ensure
	// correct substring matching. More specific names like "single_node_nccl_loopback"
	// must be checked before shorter names like "nccl" to avoid false matches.

	for i := 1; i < len(KnownTestNames); i++ {
		prev := KnownTestNames[i-1]
		curr := KnownTestNames[i]

		if len(curr) > len(prev) {
			t.Errorf("KnownTestNames must be sorted by length (longest first) for correct substring matching.\n"+
				"Found: %q (len %d) before %q (len %d)\n"+
				"Move %q before %q in the list.",
				prev, len(prev), curr, len(curr), curr, prev)
		}
	}
}
