// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

import "testing"

// The begin step's slot rule, as a pure function of the observed row and the
// stager's state: a lost slot is dropped whatever holds it; a present, inactive
// slot with no stager running is the unattended remnant and is dropped; a held
// slot (active, or its stager still running) refuses the repair; no slot, no
// action.
func TestRemnantDecision(t *testing.T) {
	cases := []struct {
		name   string
		obs    slotObs
		stager bool
		drop   bool
		refuse bool
		kind   string
	}{
		{"absent", slotObs{}, false, false, false, ""},
		{"lost, inactive", slotObs{exists: true, walStatus: "lost"}, false, true, false, "lost"},
		{"lost, still attached", slotObs{exists: true, active: true, walStatus: "lost"}, true, true, false, "lost"},
		{"unattended", slotObs{exists: true, walStatus: "reserved"}, false, true, false, "unattended"},
		{"active walsender", slotObs{exists: true, active: true, walStatus: "reserved"}, false, false, true, "attended"},
		{"inactive but the stager runs", slotObs{exists: true, walStatus: "reserved"}, true, false, true, "attended"},
	}
	for _, c := range cases {
		drop, refuse, kind := remnantDecision(c.obs, c.stager)
		if drop != c.drop || refuse != c.refuse || kind != c.kind {
			t.Errorf("%s: remnantDecision = (%v, %v, %q), want (%v, %v, %q)", c.name, drop, refuse, kind, c.drop, c.refuse, c.kind)
		}
	}
}

// A pending repair manifest whose slot is present but lost restarts the begin
// step from the record (the slot cannot stream, nothing below the manifest is
// live); a present, streamable slot is an earlier attempt's finished work.
func TestPendingManifestSlotUsable(t *testing.T) {
	if pendingManifestSlotUsable(slotObs{}) {
		t.Error("an absent slot must not count as usable")
	}
	if pendingManifestSlotUsable(slotObs{exists: true, walStatus: "lost"}) {
		t.Error("a lost slot must not count as usable: the run goes back to stopped and begins again")
	}
	for _, st := range []string{"reserved", "extended", "unreserved", ""} {
		if !pendingManifestSlotUsable(slotObs{exists: true, walStatus: st}) {
			t.Errorf("a present slot with wal_status %q must count as usable", st)
		}
	}
}
