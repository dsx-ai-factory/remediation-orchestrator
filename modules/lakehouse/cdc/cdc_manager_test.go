// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import "testing"

// cdcSlotLostAfterSeed is the stop-on-slot-loss gate: after a run has been
// seeded, a gone/invalidated slot means STOP (quit), not auto-re-seed; before
// the first seed a missing slot is just the initial bootstrap.
func TestCdcSlotLostAfterSeed(t *testing.T) {
	cases := []struct {
		name       string
		seededOnce bool
		probe      cdcProbeResult
		want       bool
	}{
		{"never seeded, no slot yet → initial bootstrap", false, cdcProbeResult{SlotExists: false}, false},
		{"never seeded, slot present → keep bootstrapping", false, cdcProbeResult{SlotExists: true}, false},
		{"seeded + healthy slot → keep running", true, cdcProbeResult{SlotExists: true, SlotLost: false}, false},
		{"seeded, slot gone (watchdog dropped) → stop", true, cdcProbeResult{SlotExists: false}, true},
		{"seeded, slot invalidated (wal_status=lost) → stop", true, cdcProbeResult{SlotExists: true, SlotLost: true}, true},
	}
	for _, c := range cases {
		p := c.probe
		if got := cdcSlotLostAfterSeed(c.seededOnce, &p); got != c.want {
			t.Errorf("%s: cdcSlotLostAfterSeed(%v, %+v) = %v, want %v", c.name, c.seededOnce, c.probe, got, c.want)
		}
	}
}
