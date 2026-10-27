// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import "testing"

func TestIsValidRunRecommendation(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"retest", RunRecommendationRetest, true},
		{"escalate", RunRecommendationEscalateHardware, true},
		{"hold", RunRecommendationHold, true},
		{"lowercase rejected", "retest", false},
		{"unknown rejected", "FOO", false},
		{"empty rejected", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsValidRunRecommendation(tt.in); got != tt.want {
				t.Errorf("IsValidRunRecommendation(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}
