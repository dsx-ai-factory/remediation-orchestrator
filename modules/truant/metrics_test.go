// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package truant

import (
	"errors"
	"testing"
)

func TestFactCheckRunSucceeded(t *testing.T) {
	tests := []struct {
		name   string
		result *FactCheckActionHandlerResult
		want   bool
	}{
		{name: "no action errors", result: &FactCheckActionHandlerResult{}, want: true},
		{name: "action error", result: &FactCheckActionHandlerResult{Errors: []error{errors.New("action failed")}}, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := factCheckRunSucceeded(test.result); got != test.want {
				t.Errorf("factCheckRunSucceeded() = %v, want %v", got, test.want)
			}
		})
	}
}
