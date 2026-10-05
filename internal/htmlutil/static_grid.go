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
	"strings"
)

// StaticGrid renders read-only tabular data as a flat, striped nve-grid. It
// exists so consumers that need a small non-interactive grid — for example a
// detail grid inside an accordion sub-row, where the interactive NewTable
// machinery (provider, routing, pagination) does not fit — render through this
// shared layer instead of hand-writing nve-grid markup, keeping every nve-grid
// usage inside htmlutil. Each cell is caller-rendered template.HTML: escape
// untrusted text with template.HTMLEscapeString before passing it in.
//
// Columns are fixed equal-width (flex: 1 1 0%); a caller needing per-column
// widths should use NewTable instead.
type StaticGrid struct {
	Headers   []string          // Column header labels (escaped on render)
	Rows      [][]template.HTML // Per-row, per-column pre-rendered cell content
	CellClass string            // Optional class applied to every cell (caller-controlled constant, not user input)
}

// Render returns the grid markup. Each row should carry len(Headers) cells; a
// shorter or longer row is rendered as-is (no padding, no error), so keeping
// row length aligned with Headers is the caller's responsibility.
func (g StaticGrid) Render() template.HTML {
	var sb strings.Builder
	sb.WriteString(`<nve-grid container="flat" stripe style="width: 100%; max-width: 100%; min-width: 0">`)
	sb.WriteString(`<nve-grid-header>`)
	for _, h := range g.Headers {
		sb.WriteString(`<nve-grid-column style="min-width: 0; flex: 1 1 0%">`)
		sb.WriteString(template.HTMLEscapeString(h))
		sb.WriteString(`</nve-grid-column>`)
	}
	sb.WriteString(`</nve-grid-header>`)

	cellOpen := `<nve-grid-cell>`
	if g.CellClass != "" {
		cellOpen = `<nve-grid-cell class="` + template.HTMLEscapeString(g.CellClass) + `">`
	}
	for _, row := range g.Rows {
		sb.WriteString(`<nve-grid-row>`)
		for _, cell := range row {
			sb.WriteString(cellOpen)
			sb.WriteString(string(cell))
			sb.WriteString(`</nve-grid-cell>`)
		}
		sb.WriteString(`</nve-grid-row>`)
	}
	sb.WriteString(`</nve-grid>`)
	return template.HTML(sb.String())
}
