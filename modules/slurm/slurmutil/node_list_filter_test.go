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
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestNewNodeListFilter(t *testing.T) {
	inputs := []string{"", "   ", "node01", "node[01-03]", "node[abc"}
	for _, input := range inputs {
		t.Run(input, func(t *testing.T) {
			nf, err := NewNodeListFilter(input)
			if err != nil {
				t.Fatalf("NewNodeListFilter(%q) unexpected error: %v", input, err)
			}
			if nf == nil {
				t.Fatalf("NewNodeListFilter(%q) = nil, want non-nil", input)
			}
		})
	}
}

func TestNodeListFilter_Matches(t *testing.T) {
	tests := []struct {
		name   string
		filter string
		value  string
		want   bool
	}{
		{
			name:   "empty filter matches any value",
			filter: "",
			value:  "anything",
			want:   true,
		},
		{
			name:   "whitespace filter matches any value",
			filter: "   ",
			value:  "anything",
			want:   true,
		},
		{
			name:   "leading and trailing whitespace is trimmed",
			filter: " node01 ",
			value:  "node01",
			want:   true,
		},
		{
			name:   "case insensitive substring match",
			filter: "NODE",
			value:  "node01",
			want:   true,
		},
		{
			name:   "no match",
			filter: "node01",
			value:  "node02",
			want:   false,
		},
		{
			name:   "node list range match",
			filter: " node[01-03] ",
			value:  "node02",
			want:   true,
		},
		{
			name:   "node list with commas match",
			filter: "node[01,03,05]",
			value:  "node03",
			want:   true,
		},
		{
			name:   "multi-dim match",
			filter: "node[01-02]u[00-01]",
			value:  "node01u00",
			want:   true,
		},
		{
			name:   "expanded value as substring of larger value",
			filter: "node[01-02]",
			value:  "breakfix-node01-12345",
			want:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nf, err := NewNodeListFilter(tt.filter)
			if err != nil {
				t.Fatalf("NewNodeListFilter(%q) unexpected error: %v", tt.filter, err)
			}
			if got := nf.Matches(tt.value); got != tt.want {
				t.Errorf("NodeListFilter(%q).Matches(%q) = %v, want %v", tt.filter, tt.value, got, tt.want)
			}
		})
	}
}

func TestNodeListFilter_SQLCondition(t *testing.T) {
	t.Run("nil receiver returns match-all", func(t *testing.T) {
		var nf *NodeListFilter
		cond, params := nf.SQLCondition("hostname", "host")
		if cond != "TRUE" {
			t.Errorf("got condition %q, want %q", cond, "TRUE")
		}
		if params != nil {
			t.Errorf("got params %v, want nil", params)
		}
	})

	t.Run("empty filter produces TRUE", func(t *testing.T) {
		nf, err := NewNodeListFilter("")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		cond, params := nf.SQLCondition("hostname", "host")
		if cond != "TRUE" {
			t.Errorf("got condition %q, want TRUE", cond)
		}
		if params != nil {
			t.Errorf("got params %v, want nil", params)
		}
	})

	t.Run("plain text produces ILIKE", func(t *testing.T) {
		nf, err := NewNodeListFilter("node01")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		cond, params := nf.SQLCondition("hostname", "host")
		if cond != "hostname ILIKE @host" {
			t.Errorf("got condition %q, want %q", cond, "hostname ILIKE @host")
		}
		if v, ok := params["host"]; !ok || v != "%node01%" {
			t.Errorf("got params %v, want host=%%node01%%", params)
		}
	})

	t.Run("node list produces ILIKE ANY with wildcards", func(t *testing.T) {
		nf, err := NewNodeListFilter("node[01-03]")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		cond, params := nf.SQLCondition("hostname", "host")
		if cond != "hostname ILIKE ANY(@host)" {
			t.Errorf("got condition %q, want %q", cond, "hostname ILIKE ANY(@host)")
		}
		vals, ok := params["host"].([]string)
		if !ok {
			t.Fatalf("params[host] is %T, want []string", params["host"])
		}
		if len(vals) != 3 {
			t.Errorf("got %d values, want 3", len(vals))
		}
		for _, v := range vals {
			if !strings.HasPrefix(v, "%") || !strings.HasSuffix(v, "%") {
				t.Errorf("pattern %q missing %% wildcards", v)
			}
		}
	})
}

// TestNodeListFilter_MarshalByValue pins MarshalJSON to a value receiver. The
// production activity args hold a *NodeListFilter, so the boundary test in the
// slurm package only exercises the pointer path; a pointer-receiver MarshalJSON
// is silently skipped when a NodeListFilter is marshaled by value and the value
// is not addressable, which would reintroduce the dropped-filter bug. This is
// the one facet that boundary test cannot cover.
func TestNodeListFilter_MarshalByValue(t *testing.T) {
	orig, err := NewNodeListFilter("node[01-03]")
	if err != nil {
		t.Fatalf("NewNodeListFilter unexpected error: %v", err)
	}
	wantCond, _ := orig.SQLCondition("hostname", "host")

	// Marshal the value (not the pointer) via an interface so it is not addressable.
	data, err := json.Marshal(any(*orig))
	if err != nil {
		t.Fatalf("Marshal unexpected error: %v", err)
	}
	var round NodeListFilter
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatalf("Unmarshal unexpected error: %v", err)
	}

	gotCond, _ := round.SQLCondition("hostname", "host")
	if gotCond != wantCond {
		t.Errorf("after value round-trip condition = %q, want %q (payload %s)", gotCond, wantCond, data)
	}
}

func TestNodeListFilter_ExpansionLimit(t *testing.T) {
	huge := fmt.Sprintf("node[0000-%04d]", MaxNodeListExpansion)
	_, err := NewNodeListFilter(huge)
	if err == nil {
		t.Fatal("expected error for over-limit expansion")
	}
	var expansionErr *NodeListExpansionError
	if !errors.As(err, &expansionErr) {
		t.Fatalf("expected NodeListExpansionError, got: %T", err)
	}
	if expansionErr.Limit != MaxNodeListExpansion {
		t.Errorf("expected limit %d, got %d", MaxNodeListExpansion, expansionErr.Limit)
	}
}
