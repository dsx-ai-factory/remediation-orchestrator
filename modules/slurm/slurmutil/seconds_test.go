// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurmutil

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSecondsSinceEpochUnmarshalJSON(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantSet   bool
		wantInf   bool
		wantValue int64
		wantErr   bool
	}{
		{
			name:      "object form",
			input:     `{"set":true,"infinite":false,"number":123}`,
			wantSet:   true,
			wantInf:   false,
			wantValue: 123,
		},
		{
			name:      "integer form",
			input:     `456`,
			wantSet:   true,
			wantInf:   false,
			wantValue: 456,
		},
		{
			name:      "rfc3339 string form",
			input:     `"2025-01-02T03:04:05Z"`,
			wantSet:   true,
			wantInf:   false,
			wantValue: time.Date(2025, time.January, 2, 3, 4, 5, 0, time.UTC).Unix(),
		},
		{
			name:      "slurm local-time string form",
			input:     `"2025-01-02T03:04:05"`,
			wantSet:   true,
			wantInf:   false,
			wantValue: time.Date(2025, time.January, 2, 3, 4, 5, 0, time.UTC).Unix(),
		},
		{
			name:    "invalid form",
			input:   `"not-a-time"`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got SecondsSinceEpoch
			err := json.Unmarshal([]byte(tt.input), &got)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Set != tt.wantSet {
				t.Fatalf("Set mismatch: got %v want %v", got.Set, tt.wantSet)
			}
			if got.Infinite != tt.wantInf {
				t.Fatalf("Infinite mismatch: got %v want %v", got.Infinite, tt.wantInf)
			}
			if got.Number != tt.wantValue {
				t.Fatalf("Number mismatch: got %d want %d", got.Number, tt.wantValue)
			}
		})
	}
}
