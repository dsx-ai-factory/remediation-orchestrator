// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"strings"
	"testing"
)

func TestEditDomainNoteJS(t *testing.T) {
	// A domain containing a quote must still yield a valid, escaped JS literal.
	if got := editDomainNoteJS(`ab"c`); got != `editDomainNote("ab\"c")` {
		t.Fatalf("unexpected JS handler: %q", got)
	}
}

func TestFormatDomainNoteCell(t *testing.T) {
	empty := string(formatDomainNoteCell(domainNoteCell{Domain: "d1"}))
	if !strings.Contains(empty, "Add note") || !strings.Contains(empty, "editDomainNote(") {
		t.Fatalf("empty note cell missing add-note affordance: %s", empty)
	}

	// A note must never render as live markup in the table.
	cell := string(formatDomainNoteCell(domainNoteCell{Domain: "d1", Note: "<b>hi</b>"}))
	if strings.Contains(cell, "<b>hi</b>") {
		t.Fatalf("note HTML must be escaped: %s", cell)
	}
	if !strings.Contains(cell, "&lt;b&gt;hi&lt;/b&gt;") {
		t.Fatalf("expected escaped note text: %s", cell)
	}

	if got := string(formatDomainNoteCell("not a cell")); got != "-" {
		t.Fatalf("expected placeholder for wrong type, got %q", got)
	}
}
