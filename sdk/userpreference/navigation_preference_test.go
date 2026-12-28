// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package userpreference

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNavigationPreferencesValidation(t *testing.T) {
	for _, body := range []string{
		`{"formatVersion":1,"pins":[]}`,
		`{"formatVersion":1,"pins":["/history?tenant=configured"]}`,
		`{"formatVersion":1,"pins":["/screen-test/domains-summary?filter_in_cluster=yes"]}`,
		`{"formatVersion":1,"pins":["/history?state=active&label=hello%20world","/history?state=done"]}`,
		`{"formatVersion":1,"pins":["/history","/unavailable-module/page"]}`,
	} {
		if err := Validate("navigation", "pinned-pages", json.RawMessage(body)); err != nil {
			t.Errorf("valid document %s: %v", body, err)
		}
	}
	for _, body := range []string{
		`null`,
		`{"formatVersion":2,"pins":[]}`,
		`{"formatVersion":1,"pins":null}`,
		`{"formatVersion":1,"pins":[],"unknown":true}`,
		`{"formatVersion":1,"pins":["/history","/history"]}`,
		`{"formatVersion":1,"pins":[42]}`,
		`{"formatVersion":1,"pins":[]} {}`,
	} {
		if err := Validate("navigation", "pinned-pages", json.RawMessage(body)); err == nil {
			t.Errorf("accepted invalid document %s", body)
		}
	}
	for _, path := range []string{"", "history", "https://example.com", "//example.com", `/\example.com`, "/history#fragment", "/white space", "/control\n", "/" + strings.Repeat("x", 256)} {
		body, err := json.Marshal(NavigationPreferences{FormatVersion: 1, Pins: []string{path}})
		if err != nil {
			t.Fatal(err)
		}
		if err := Validate("navigation", "pinned-pages", body); err == nil {
			t.Errorf("accepted invalid path %q", path)
		}
	}
	body, err := json.Marshal(NavigationPreferences{FormatVersion: 1, Pins: make([]string, 129)})
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate("navigation", "pinned-pages", body); err == nil {
		t.Error("accepted too many pins")
	}
}

func TestNavigationLayoutValidation(t *testing.T) {
	for _, position := range []string{"top", "side"} {
		if err := Validate("navigation", "layout", json.RawMessage(`{"formatVersion":1,"position":"`+position+`"}`)); err != nil {
			t.Errorf("position %s: %v", position, err)
		}
	}
	for _, body := range []string{
		`null`,
		`{"formatVersion":1}`,
		`{"formatVersion":2,"position":"side"}`,
		`{"formatVersion":1,"position":"bottom"}`,
		`{"formatVersion":1,"position":"side","pins":[]}`,
		`{"formatVersion":1,"pins":[]}`,
		`{"formatVersion":1,"position":"top"} {}`,
	} {
		if err := Validate("navigation", "layout", json.RawMessage(body)); err == nil {
			t.Errorf("accepted invalid layout %s", body)
		}
	}
	for _, key := range []string{"pinned-pages", "unknown"} {
		if err := Validate("navigation", key, json.RawMessage(`{"formatVersion":1,"position":"top"}`)); err == nil {
			t.Errorf("accepted layout under key %s", key)
		}
	}
}

func TestNavigationRejectsAmbiguousWireDocuments(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"pinned-pages", `{"FormatVersion":1,"pins":[]}`},
		{"pinned-pages", `{"formatVersion":1,"Pins":[]}`},
		{"pinned-pages", `{"formatVersion":1,"pins":[],"pins":[]}`},
		{"pinned-pages", `{"formatVersion":1,"pins":["/history\uFEFF"]}`},
		{"layout", `{"FormatVersion":1,"position":"top"}`},
		{"layout", `{"formatVersion":1,"Position":"top"}`},
		{"layout", `{"formatVersion":1,"position":"top","position":null}`},
		{"layout", `{"formatVersion":1,"formatVersion":null,"position":"top"}`},
	} {
		t.Run(tc.value, func(t *testing.T) {
			if err := Validate("navigation", tc.key, json.RawMessage(tc.value)); err == nil {
				t.Errorf("accepted ambiguous document %s", tc.value)
			}
		})
	}
}
