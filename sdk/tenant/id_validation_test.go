// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenant

import (
	"strings"
	"testing"
)

func TestValidateID(t *testing.T) {
	tests := []struct {
		name    string
		id      string
		wantErr string
	}{
		{name: "default tenant", id: DefaultTenantID},
		{name: "lowercase letters", id: "tenant"},
		{name: "digits", id: "tenant123"},
		{name: "hyphenated slug", id: "pdx-prod-1"},
		{name: "empty", wantErr: "id is required"},
		{name: "colon", id: "pdx:prod", wantErr: "must not contain ':'"},
		{name: "space", id: "pdx prod", wantErr: "must not contain whitespace"},
		{name: "leading whitespace", id: " pdx-prod", wantErr: "must not contain whitespace"},
		{name: "tab", id: "pdx\tprod", wantErr: "must not contain whitespace"},
		{name: "unicode whitespace", id: "pdx\u00a0prod", wantErr: "must not contain whitespace"},
		{name: "uppercase", id: "PDX-prod", wantErr: "only lowercase letters, digits, and hyphens"},
		{name: "underscore", id: "pdx_prod", wantErr: "only lowercase letters, digits, and hyphens"},
		{name: "period", id: "pdx.prod", wantErr: "only lowercase letters, digits, and hyphens"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateID(tt.id)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateID(%q) returned error: %v", tt.id, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ValidateID(%q) error = %v, want error containing %q", tt.id, err, tt.wantErr)
			}
		})
	}
}
