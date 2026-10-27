// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"slices"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestFilterNavItems(t *testing.T) {
	t.Parallel()

	childIDs := func(items []tenant.NavItem) []string {
		ids := make([]string, len(items))
		for i, item := range items {
			ids[i] = item.ID
		}
		return ids
	}
	fullChildren := (&Module{}).RegisterUI().NavItems[0].Children
	fullChildIDs := childIDs(fullChildren)
	childrenWithoutTopology := slices.DeleteFunc(slices.Clone(fullChildIDs), func(id string) bool {
		return id == clusterTopologyNavID || id == domainsSummaryNavID || id == domainsBurnupNavID
	})

	tests := []struct {
		name           string
		tenantCtx      *tenant.TenantContext
		items          []tenant.NavItem
		wantTopIDs     []string
		wantChildrenOf map[string][]string
	}{
		{
			name:       "nil tenantCtx returns items unchanged",
			tenantCtx:  nil,
			items:      slices.Clone(fullChildren),
			wantTopIDs: fullChildIDs,
		},
		{
			name:       "TopologyAvailable true keeps cluster-topology",
			tenantCtx:  &tenant.TenantContext{TopologyAvailable: true},
			items:      slices.Clone(fullChildren),
			wantTopIDs: fullChildIDs,
		},
		{
			name:       "TopologyAvailable false removes the topology-gated pages",
			tenantCtx:  &tenant.TenantContext{TopologyAvailable: false},
			items:      slices.Clone(fullChildren),
			wantTopIDs: childrenWithoutTopology,
		},
		{
			name:      "filters cluster-topology from children recursively",
			tenantCtx: &tenant.TenantContext{TopologyAvailable: false},
			items: []tenant.NavItem{
				{ID: "screentest", Label: "Screen Tests", Children: slices.Clone(fullChildren)},
			},
			wantTopIDs: []string{"screentest"},
			wantChildrenOf: map[string][]string{
				"screentest": childrenWithoutTopology,
			},
		},
	}

	for i := range tests {
		tt := tests[i]
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := filterNavItems(tt.tenantCtx, tt.items)
			gotIDs := childIDs(got)
			if !slices.Equal(gotIDs, tt.wantTopIDs) {
				t.Errorf("top-level IDs: got %v, want %v", gotIDs, tt.wantTopIDs)
			}
			for parentID, wantChildren := range tt.wantChildrenOf {
				for _, item := range got {
					if item.ID == parentID {
						gotChildren := childIDs(item.Children)
						if !slices.Equal(gotChildren, wantChildren) {
							t.Errorf("children of %q: got %v, want %v", parentID, gotChildren, wantChildren)
						}
					}
				}
			}
		})
	}
}

func TestRegisterUIIncludesTouchlessLog(t *testing.T) {
	t.Parallel()

	children := (&Module{}).RegisterUI().NavItems[0].Children
	for _, item := range children {
		if item.ID != "touchless-log" {
			continue
		}
		if item.Label != "Touchless Log" {
			t.Fatalf("touchless log label = %q, want Touchless Log", item.Label)
		}
		if item.Path != touchlessLogBasePath {
			t.Fatalf("touchless log path = %q, want %q", item.Path, touchlessLogBasePath)
		}
		return
	}

	t.Fatal("Touchless Log nav item not found")
}

func TestRegisterUIPutsSniffCoverageInScreenTests(t *testing.T) {
	t.Parallel()

	items := (&Module{}).RegisterUI().NavItems
	if len(items) != 1 || items[0].ID != "screentest" {
		t.Fatalf("nav groups = %+v, want only Screen Tests", items)
	}

	var sniff *tenant.NavItem
	launchOrder := -1
	for i := range items[0].Children {
		child := &items[0].Children[i]
		if child.ID == sniffCoverageNavID {
			sniff = child
		}
		if child.ID == "launch-new" {
			launchOrder = child.Order
		}
	}
	if sniff == nil {
		t.Fatal("Sniff Coverage nav item not found in Screen Tests")
	}
	if sniff.Path != sniffCoverageBasePath {
		t.Errorf("sniff coverage path = %q, want %q", sniff.Path, sniffCoverageBasePath)
	}
	if sniff.Label != "Sniff Coverage" {
		t.Errorf("sniff coverage label = %q, want Sniff Coverage", sniff.Label)
	}
	// Launch New is the menu's action button, so it stays after the page links.
	if launchOrder < 0 || sniff.Order >= launchOrder {
		t.Errorf("sniff coverage order = %d, Launch New order = %d", sniff.Order, launchOrder)
	}
}
