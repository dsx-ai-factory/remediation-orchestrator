// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
