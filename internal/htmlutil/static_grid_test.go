// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package htmlutil

import (
	"html/template"
	"testing"
)

// TestStaticGridRender pins the exact markup so it matches the hand-rolled
// nve-grid it replaced (flat/striped grid, per-column flex style, per-cell
// class), and confirms text cells and pre-rendered HTML cells (e.g. a badge)
// both pass through as the caller rendered them.
func TestStaticGridRender(t *testing.T) {
	g := StaticGrid{
		Headers:   []string{"Name", "Passed"},
		Rows:      [][]template.HTML{{"gpu-burn", `<nve-badge>True</nve-badge>`}},
		CellClass: "single-node-detail-text-cell",
	}
	want := `<nve-grid container="flat" stripe style="width: 100%; max-width: 100%; min-width: 0">` +
		`<nve-grid-header>` +
		`<nve-grid-column style="min-width: 0; flex: 1 1 0%">Name</nve-grid-column>` +
		`<nve-grid-column style="min-width: 0; flex: 1 1 0%">Passed</nve-grid-column>` +
		`</nve-grid-header>` +
		`<nve-grid-row>` +
		`<nve-grid-cell class="single-node-detail-text-cell">gpu-burn</nve-grid-cell>` +
		`<nve-grid-cell class="single-node-detail-text-cell"><nve-badge>True</nve-badge></nve-grid-cell>` +
		`</nve-grid-row>` +
		`</nve-grid>`
	if got := string(g.Render()); got != want {
		t.Errorf("StaticGrid.Render() mismatch:\n got: %s\nwant: %s", got, want)
	}
}

// TestStaticGridRenderNoCellClass verifies cells render without a class attribute
// when CellClass is empty.
func TestStaticGridRenderNoCellClass(t *testing.T) {
	g := StaticGrid{Headers: []string{"H"}, Rows: [][]template.HTML{{"v"}}}
	want := `<nve-grid container="flat" stripe style="width: 100%; max-width: 100%; min-width: 0">` +
		`<nve-grid-header><nve-grid-column style="min-width: 0; flex: 1 1 0%">H</nve-grid-column></nve-grid-header>` +
		`<nve-grid-row><nve-grid-cell>v</nve-grid-cell></nve-grid-row>` +
		`</nve-grid>`
	if got := string(g.Render()); got != want {
		t.Errorf("StaticGrid.Render() (no class) mismatch:\n got: %s\nwant: %s", got, want)
	}
}
