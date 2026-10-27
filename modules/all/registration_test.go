// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package all_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
)

// Production public binaries import this aggregate rather than individual modules.
func TestScreenTestPublicAggregate(t *testing.T) {
	for _, name := range []string{"screentest", "screentest_results", "touchless", "validation"} {
		count := 0
		for _, registered := range modules.RegisteredConstructs() {
			if registered.Name == name {
				count++
			}
		}
		if count != 1 {
			t.Errorf("constructors for %s = %d, want 1", name, count)
		}
	}
}
