// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"testing"
)

// destinationRoleOnPass answers one question — where a pass leaves to — from
// the same terminality split the routing comments describe
func TestGraduationDestination(t *testing.T) {
	terminal := phaseSpec{OnPassToGraduationRole: "prod"}
	if got := terminal.destinationRoleOnPass(); got != "prod" {
		t.Errorf("terminal destinationRoleOnPass() = %q, want the declared exit role", got)
	}
	nonTerminal := phaseSpec{NextPhaseRole: "mnst_pool"}
	if got := nonTerminal.destinationRoleOnPass(); got != "mnst_pool" {
		t.Errorf("non-terminal destinationRoleOnPass() = %q, want the next phase's role", got)
	}
}
