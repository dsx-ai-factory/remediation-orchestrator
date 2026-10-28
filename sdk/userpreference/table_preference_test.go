// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package userpreference

import (
	"fmt"
	"testing"
)

func TestTablePreferencesValidate(t *testing.T) {
	visible := false
	width := 320
	tests := []struct {
		name  string
		prefs TablePreferences
		valid bool
	}{
		{name: "empty document", prefs: EmptyTable(), valid: true},
		{name: "visibility and width", prefs: TablePreferences{FormatVersion: 1, Columns: map[string]ColumnPreference{"hostname": {Visible: &visible, WidthPx: &width}}}, valid: true},
		{name: "missing columns", prefs: TablePreferences{FormatVersion: 1}, valid: false},
		{name: "unsupported version", prefs: TablePreferences{FormatVersion: 2, Columns: map[string]ColumnPreference{}}, valid: false},
		{name: "empty override", prefs: TablePreferences{FormatVersion: 1, Columns: map[string]ColumnPreference{"hostname": {}}}, valid: false},
		{name: "too narrow", prefs: TablePreferences{FormatVersion: 1, Columns: map[string]ColumnPreference{"hostname": {WidthPx: intPointer(59)}}}, valid: false},
		{name: "too wide", prefs: TablePreferences{FormatVersion: 1, Columns: map[string]ColumnPreference{"hostname": {WidthPx: intPointer(4001)}}}, valid: false},
		{name: "dynamic column ID", prefs: TablePreferences{FormatVersion: 1, Columns: map[string]ColumnPreference{"matrix test/name": {Visible: &visible}}}, valid: true},
		{name: "invalid column ID", prefs: TablePreferences{FormatVersion: 1, Columns: map[string]ColumnPreference{"bad\nname": {Visible: &visible}}}, valid: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.prefs.Validate(); (err == nil) != tt.valid {
				t.Fatalf("Validate() error = %v, want valid = %t", err, tt.valid)
			}
		})
	}
}

func intPointer(value int) *int { return &value }

func TestTablePreferencesValidateColumnLimit(t *testing.T) {
	visible := true
	prefs := EmptyTable()
	for i := 0; i < maxColumns+1; i++ {
		prefs.Columns[fmt.Sprintf("column-%d", i)] = ColumnPreference{Visible: &visible}
	}
	if err := prefs.Validate(); err == nil {
		t.Fatal("Validate accepted too many columns")
	}
}
