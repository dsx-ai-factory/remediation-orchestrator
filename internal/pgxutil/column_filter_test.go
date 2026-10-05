// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package pgxutil

import (
	"encoding/json"
	"testing"
)

func TestMatchAnyExact_SQLCondition(t *testing.T) {
	t.Run("single value", func(t *testing.T) {
		f := MatchAnyExact("Node01")
		cond, args := f.SQLCondition("hostname", "host")
		if cond != "hostname = @host" {
			t.Errorf("got condition %q, want %q", cond, "hostname = @host")
		}
		if v, ok := args["host"]; !ok || v != "Node01" {
			t.Errorf("got args %v, want host=Node01", args)
		}
	})

	t.Run("multiple values", func(t *testing.T) {
		f := MatchAnyExact("Node01", "Node02")
		cond, args := f.SQLCondition("hostname", "host")
		if cond != "hostname = ANY(@host)" {
			t.Errorf("got condition %q, want %q", cond, "hostname = ANY(@host)")
		}
		vals, ok := args["host"].([]string)
		if !ok {
			t.Fatalf("args[host] is %T, want []string", args["host"])
		}
		if len(vals) != 2 {
			t.Errorf("got %d values, want 2", len(vals))
		}
	})
}

func TestMatchAnyExact_Matches(t *testing.T) {
	f := MatchAnyExact("Node01", "Node02")
	if !f.Matches("Node01") {
		t.Error("expected Node01 to match")
	}
	if f.Matches("node01") {
		t.Error("expected case-sensitive: node01 should not match")
	}
	if f.Matches("Node03") {
		t.Error("expected Node03 not to match")
	}
}

func TestMatchAnySubstring_SQLCondition(t *testing.T) {
	t.Run("single substring", func(t *testing.T) {
		f := MatchAnySubstring("rack1")
		cond, args := f.SQLCondition("hostname", "host")
		if cond != "hostname ILIKE @host" {
			t.Errorf("got condition %q, want %q", cond, "hostname ILIKE @host")
		}
		if v, ok := args["host"]; !ok || v != "%rack1%" {
			t.Errorf("got args %v, want host=%%rack1%%", args)
		}
	})

	t.Run("multiple substrings", func(t *testing.T) {
		f := MatchAnySubstring("rack1", "rack2")
		cond, args := f.SQLCondition("hostname", "host")
		if cond != "hostname ILIKE ANY(@host)" {
			t.Errorf("got condition %q, want %q", cond, "hostname ILIKE ANY(@host)")
		}
		vals, ok := args["host"].([]string)
		if !ok {
			t.Fatalf("args[host] is %T, want []string", args["host"])
		}
		if len(vals) != 2 || vals[0] != "%rack1%" || vals[1] != "%rack2%" {
			t.Errorf("got %v, want [%%rack1%% %%rack2%%]", vals)
		}
	})
}

func TestMatchAnySubstring_Matches(t *testing.T) {
	f := MatchAnySubstring("rack1")
	if !f.Matches("dgx-rack1-node01") {
		t.Error("expected substring match")
	}
	if !f.Matches("DGX-RACK1-NODE01") {
		t.Error("expected case-insensitive match")
	}
	if f.Matches("dgx-rack2-node01") {
		t.Error("expected no match")
	}
}

func TestMatchPrefix_SQLCondition(t *testing.T) {
	f := MatchPrefix("NVL72001")
	cond, args := f.SQLCondition("hostname", "host")
	if cond != "hostname ILIKE @host" {
		t.Errorf("got condition %q, want %q", cond, "hostname ILIKE @host")
	}
	if v, ok := args["host"]; !ok || v != "NVL72001%" {
		t.Errorf("got args %v, want host=NVL72001%%", args)
	}
}

func TestMatchPrefix_Matches(t *testing.T) {
	f := MatchPrefix("NVL72001")
	if !f.Matches("nvl72001-node01") {
		t.Error("expected case-insensitive prefix match")
	}
	if f.Matches("NVL72002-node01") {
		t.Error("expected no match for different prefix")
	}
}

func TestColumnFilter_MarshalJSON(t *testing.T) {
	filters := []ColumnFilter{
		MatchAnyExact("a"),
		MatchAnySubstring("b"),
		MatchPrefix("c"),
	}
	for _, f := range filters {
		_, err := json.Marshal(f)
		if err == nil {
			t.Errorf("expected MarshalJSON to return error for %T", f)
		}
	}
}

func TestFilterBuilder_Apply(t *testing.T) {
	fb := NewFilterBuilder()
	fb.Eq("status", "active")
	fb.Apply("hostname", "host_filter", MatchAnySubstring("rack1"))
	clause, args := fb.Build()

	if clause == "" {
		t.Fatal("expected non-empty clause")
	}
	if _, ok := args["status"]; !ok {
		t.Error("expected status arg")
	}
	if _, ok := args["host_filter"]; !ok {
		t.Error("expected host_filter arg")
	}
}
