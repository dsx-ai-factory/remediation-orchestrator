// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { ReactNode } from 'react'
import { Fragment, useEffect, useMemo, useRef, useState } from 'react'
import './DataTable.css'

// Consumers' initial pageSize must be a member of this list or the pager's
// step selector will not reflect it.
const PAGE_SIZE_OPTIONS: readonly number[] = [25, 50, 100, 250]

export type Column<T> = {
    id: string
    header: string
    // Percentage width (e.g. "12%"). Omit for auto width.
    width?: string
    // Maps to nve-grid-column's column-align attribute; use 'end' for numerics.
    align?: 'start' | 'end'
    render: (row: T) => ReactNode
    /**
     * Wraps the cell content in an anchor — the house pattern for row actions
     * instead of dedicated action columns.
     */
    href?: (row: T) => string
    // Grouping: a groupable column appears in the table-owned "Group by"
    // dropdown.
    groupable?: boolean
    /** Dropdown/header label; falls back to `header`. */
    groupByLabel?: string
    /**
     * Group key for a row. Required when `groupable`, because render() output is
     * a ReactNode and cannot key a group.
     */
    groupKey?: (row: T) => string
}

type DataTableProps<T> = {
    // Must be referentially stable (module constant or memoized) — the
    // grouping memos key on column identity.
    columns: readonly Column<T>[]
    rows: readonly T[]
    // Stable identity for React keys; domain knowledge the table cannot infer.
    rowKey: (row: T) => string
    // Prefix for data-testid attributes: `${testId}-grid`, `${testId}-row`,
    // `${testId}-pagination`.
    testId: string
    // Out-of-range pages are clamped for display only — the parent's page
    // state is not corrected. The parent owns resetting page when rows change.
    page: number
    pageSize: number
    // Must be referentially stable (useState setters or memoized handlers);
    // unstable references re-bind the pager listeners every render.
    onPageChange: (page: number) => void
    onPageSizeChange: (pageSize: number) => void
    /**
     * Makes the whole row a link to the returned URL. Every cell without its own
     * per-column `href` wraps its content in an anchor to this URL (the same
     * per-cell anchor mechanism as `href`, applied row-wide) — so pointer +
     * click + new-tab work on every column, generically, with no assumed column.
     * A column that sets its own `href` keeps that link (no nested anchor). The
     * first row-link cell is the labelled keyboard target (see `rowHrefLabel`);
     * the rest are dropped from the tab order so keyboard tabs one link per row.
     */
    rowHref?: (row: T) => string
    /** Accessible name for the first `rowHref` cell's link (e.g. "Investigate X on host Y"). */
    rowHrefLabel?: (row: T) => string
    /** Active group column id; '' or undefined = ungrouped. */
    groupBy?: string
    onGroupByChange?: (columnId: string) => void
    /**
     * Group ordering. 'value' sorts by ascending group value; 'count' puts the
     * largest group first.
     */
    groupOrder?: 'value' | 'count'
}

/**
 * The one place that wires nve-grid and its pagination plumbing. Pages describe
 * columns and rows; they must not hand-wire nve-grid themselves.
 */

function renderCell<T>(col: Column<T>, row: T, testId: string): ReactNode {
    if (!col.href) return col.render(row)
    return (
        <a data-testid={`${testId}-link`} href={col.href(row)}>
            {col.render(row)}
        </a>
    )
}

export function DataTable<T>({
    columns,
    rows,
    rowKey,
    testId,
    page,
    pageSize,
    onPageChange,
    onPageSizeChange,
    rowHref,
    rowHrefLabel,
    groupBy,
    onGroupByChange,
    groupOrder = 'value',
}: DataTableProps<T>) {
    const groupColumn = groupBy
        ? columns.find((col) => {
              return col.id === groupBy && col.groupable
          })
        : undefined
    // Map bucketing (not sort adjacency) guarantees one bucket per distinct
    // key even when localeCompare treats two different keys as equal.
    const grouping = useMemo(() => {
        if (!groupColumn) return undefined
        const keyOf = groupColumn.groupKey!
        const buckets = new Map<string, T[]>()
        for (const row of rows) {
            const key = keyOf(row)
            const bucket = buckets.get(key)
            if (bucket) {
                bucket.push(row)
            } else {
                buckets.set(key, [row])
            }
        }
        const orderedKeys = Array.from(buckets.keys()).sort((a, b) => {
            if (groupOrder === 'count') {
                const diff = buckets.get(b)!.length - buckets.get(a)!.length
                if (diff !== 0) return diff
            }
            return a.localeCompare(b)
        })
        const orderedRows: T[] = []
        for (const key of orderedKeys) {
            orderedRows.push(...buckets.get(key)!)
        }
        return { orderedRows, keyOf, buckets }
    }, [rows, groupColumn, groupOrder])
    const totalPages = Math.max(1, Math.ceil(rows.length / pageSize))
    const safePage = Math.min(Math.max(page, 1), totalPages)
    const start = (safePage - 1) * pageSize
    const { pageRows, pageGroups } = useMemo(() => {
        const slice = (grouping?.orderedRows ?? rows).slice(
            start,
            start + pageSize
        )
        if (!grouping) {
            return { pageRows: slice, pageGroups: undefined }
        }
        const buckets: { key: string; rows: T[] }[] = []
        for (const row of slice) {
            const key = grouping.keyOf(row)
            const last = buckets[buckets.length - 1]
            if (last?.key === key) {
                last.rows.push(row)
            } else {
                buckets.push({ key, rows: [row] })
            }
        }
        return { pageRows: slice, pageGroups: buckets }
    }, [grouping, rows, start, pageSize])
    // Group headers are collapsible. Keys are namespaced by group column so a
    // value collapsed under one grouping never pre-collapses another's.
    const [collapsedKeys, setCollapsedKeys] = useState<ReadonlySet<string>>(
        new Set()
    )
    const groupableColumns = columns.filter((col) => {
        return Boolean(col.groupable)
    })
    function toggleGroup(collapseKey: string): void {
        setCollapsedKeys((prev) => {
            const next = new Set(prev)
            if (next.has(collapseKey)) {
                next.delete(collapseKey)
            } else {
                next.add(collapseKey)
            }
            return next
        })
    }
    // The group-by dropdown is a native popover; selecting an item re-renders in
    // place and nothing closes the popover, so close it explicitly on selection.
    function selectGroup(columnId: string): void {
        onGroupByChange?.(columnId)
        const dropdown = document.getElementById(`${testId}-groupby-dropdown`)
        // hidePopover() throws if the popover is not open, so guard it (matches
        // the popover-close pattern in ChartTooltip.tsx).
        if (dropdown?.matches(':popover-open')) {
            dropdown.hidePopover()
        }
    }
    // Shared by the grouped and ungrouped paths so the row markup — and the
    // optional row-link — lives in one place. When `rowHref` is set, every cell
    // WITHOUT its own per-column `href` wraps its content in an anchor to the row
    // URL (the same per-cell anchor mechanism as `href`, applied to the whole
    // row). That gives pointer + click + new-tab on every column, no hardcoded
    // column, and composes with per-column links (which keep their own anchor).
    // The first such anchor is the labelled/keyboard target; the rest are
    // tabIndex=-1 so keyboard tabs through one link per row (content stays
    // readable — aria-hidden would suppress the cell data too).
    function renderDataRow(row: T): ReactNode {
        const linkHref = rowHref?.(row)
        const firstLinkColId = linkHref
            ? columns.find((col) => !col.href)?.id
            : undefined
        return (
            <nve-grid-row
                key={rowKey(row)}
                data-testid={`${testId}-row`}
                className={linkHref ? 'datatable-linked-row' : undefined}
            >
                {columns.map((col) => {
                    const content = renderCell(col, row, testId)
                    const isFirstLink = col.id === firstLinkColId
                    return (
                        <nve-grid-cell key={col.id}>
                            {linkHref && !col.href ? (
                                <a
                                    className="datatable-row-link"
                                    data-testid={`${testId}-row-link`}
                                    href={linkHref}
                                    {...(isFirstLink
                                        ? { 'aria-label': rowHrefLabel?.(row) }
                                        : { tabIndex: -1 })}
                                >
                                    {content}
                                </a>
                            ) : (
                                content
                            )}
                        </nve-grid-cell>
                    )
                })}
            </nve-grid-row>
        )
    }
    // Keyed to the smallest step, not the current pageSize: hiding the pager
    // whenever one page suffices would strand users who select a step larger
    // than the row count, with no control left to shrink it again.
    const showPagination = rows.length > PAGE_SIZE_OPTIONS[0]

    const paginationRef = useRef<HTMLElement>(null)
    // The parent passes useState setters (onPageChange = setPage,
    // onPageSizeChange = setPageSize). React guarantees those references are
    // stable across renders, so the effect doesn't churn. nve-pagination
    // dispatches two distinct events: `change` when the page is selected,
    // `step-change` when the user picks a different page size from the
    // built-in step selector. Both update React state so the slice above
    // re-renders.
    useEffect(() => {
        const el = paginationRef.current
        if (!el) return undefined
        // stepSizes must be set as a property, not an attribute, because
        // custom-element attributes don't deserialize arrays.
        const pager = el as HTMLElement & {
            stepSizes?: readonly number[]
        }
        pager.stepSizes = PAGE_SIZE_OPTIONS
        function onChange(e: Event): void {
            const target = e.target as unknown as { value: unknown }
            const n = Number(target.value)
            if (Number.isFinite(n)) {
                onPageChange(n)
            }
        }
        function onStepChange(e: Event): void {
            const target = e.target as unknown as { step: unknown }
            const n = Number(target.step)
            if (Number.isFinite(n) && n > 0) {
                onPageSizeChange(n)
                onPageChange(1)
            }
        }
        el.addEventListener('change', onChange)
        el.addEventListener('step-change', onStepChange)
        return () => {
            el.removeEventListener('change', onChange)
            el.removeEventListener('step-change', onStepChange)
        }
        // showPagination is a dependency because the pager mounts and unmounts
        // with it; a pager that appears mid-mount must still get listeners.
    }, [onPageChange, onPageSizeChange, showPagination])

    // Validated after every hook has run so the hook order is identical on the
    // throwing render and any later valid re-render (Rules of Hooks). A groupable
    // column without a key cannot group anything — fail construction instead of
    // silently hiding the option.
    for (const col of columns) {
        if (col.groupable && !col.groupKey) {
            throw new Error(
                `DataTable: column ${col.id} is groupable but has no groupKey`
            )
        }
    }

    return (
        <nve-card>
            <nve-card-content
                nve-layout="column"
                style={{ padding: 0, overflowX: 'auto' }}
            >
                {groupableColumns.length > 0 && onGroupByChange && (
                    <div
                        nve-layout="row gap:sm"
                        style={{ padding: '8px 12px' }}
                    >
                        <nve-button
                            id={`${testId}-groupby-button`}
                            data-testid={`${testId}-groupby-button`}
                            container="flat"
                            popovertarget={`${testId}-groupby-dropdown`}
                            style={
                                groupColumn
                                    ? {
                                          '--background':
                                              'color-mix(in oklab, var(--nve-ref-color-blue-cobalt-1100) var(--nve-sys-contrast-mute-ratio), var(--nve-sys-contrast-mute-color))',
                                          '--color':
                                              'color-mix(in oklab, var(--nve-ref-color-blue-cobalt-1100), var(--nve-sys-text-emphasis-color) 16%)',
                                      }
                                    : undefined
                            }
                        >
                            <nve-icon name="bar-pill-stack"></nve-icon>
                            <span>
                                {groupColumn
                                    ? `Grouped by ${groupColumn.groupByLabel ?? groupColumn.header}`
                                    : 'Group by'}
                            </span>
                        </nve-button>
                        <nve-dropdown
                            id={`${testId}-groupby-dropdown`}
                            data-testid={`${testId}-groupby-dropdown`}
                        >
                            <nve-menu>
                                <nve-menu-item
                                    data-testid={`${testId}-groupby-none`}
                                    {...(groupColumn ? {} : { selected: true })}
                                    onClick={() => {
                                        selectGroup('')
                                    }}
                                >
                                    None
                                </nve-menu-item>
                                {groupableColumns.map((col) => {
                                    return (
                                        <nve-menu-item
                                            key={col.id}
                                            data-testid={`${testId}-groupby-${col.id}`}
                                            {...(groupColumn?.id === col.id
                                                ? { selected: true }
                                                : {})}
                                            onClick={() => {
                                                selectGroup(col.id)
                                            }}
                                        >
                                            {col.groupByLabel ?? col.header}
                                        </nve-menu-item>
                                    )
                                })}
                            </nve-menu>
                        </nve-dropdown>
                    </div>
                )}
                <nve-grid
                    stripe
                    container="flat"
                    data-testid={`${testId}-grid`}
                    style={{ width: '100%' }}
                >
                    <nve-grid-header>
                        {columns.map((col) => {
                            return (
                                <nve-grid-column
                                    key={col.id}
                                    width={col.width}
                                    column-align={col.align}
                                >
                                    {col.header}
                                </nve-grid-column>
                            )
                        })}
                    </nve-grid-header>
                    {pageGroups
                        ? pageGroups.map(({ key, rows: groupRows }) => {
                              const collapseKey = `${groupColumn!.id}:${key}`
                              const collapsed = collapsedKeys.has(collapseKey)
                              return (
                                  <Fragment key={key}>
                                      <nve-grid-row
                                          data-testid={`${testId}-group-header`}
                                      >
                                          <nve-grid-cell
                                              style={{
                                                  gridColumn: '1 / -1',
                                                  '--interaction-state-ratio':
                                                      '0',
                                                  '--padding':
                                                      'var(--nve-ref-size-200) var(--nve-ref-size-400)',
                                                  '--border-bottom':
                                                      '1px solid var(--nve-ref-border-color)',
                                              }}
                                          >
                                              <div nve-layout="row gap:sm align:vertical-center">
                                                  {/* Collapse toggle */}
                                                  <nve-icon-button
                                                      data-testid={`${testId}-group-toggle`}
                                                      container="flat"
                                                      icon-name="caret"
                                                      direction={
                                                          collapsed
                                                              ? 'right'
                                                              : 'down'
                                                      }
                                                      aria-label="Expand or collapse group"
                                                      expanded={!collapsed}
                                                      onClick={() => {
                                                          toggleGroup(
                                                              collapseKey
                                                          )
                                                      }}
                                                  ></nve-icon-button>
                                                  <div nve-layout="column gap:xs">
                                                      <span
                                                          nve-text="body lg medium emphasis"
                                                          style={{
                                                              textTransform:
                                                                  'uppercase',
                                                          }}
                                                      >
                                                          {groupColumn!
                                                              .groupByLabel ??
                                                              groupColumn!
                                                                  .header}
                                                      </span>
                                                      <div nve-layout="row gap:sm align:vertical-center">
                                                          <strong nve-text="body">
                                                              {key}
                                                          </strong>
                                                          <span nve-text="body sm">
                                                              {
                                                                  grouping!.buckets.get(
                                                                      key
                                                                  )!.length
                                                              }{' '}
                                                              in group,{' '}
                                                              {groupRows.length}{' '}
                                                              on current page
                                                          </span>
                                                      </div>
                                                  </div>
                                              </div>
                                          </nve-grid-cell>
                                      </nve-grid-row>
                                      {!collapsed &&
                                          groupRows.map((row) => {
                                              return renderDataRow(row)
                                          })}
                                  </Fragment>
                              )
                          })
                        : pageRows.map((row) => {
                              return renderDataRow(row)
                          })}
                    {showPagination && (
                        <nve-grid-footer slot="footer">
                            <nve-pagination
                                ref={paginationRef}
                                data-testid={`${testId}-pagination`}
                                value={safePage}
                                items={rows.length}
                                step={pageSize}
                            />
                        </nve-grid-footer>
                    )}
                </nve-grid>
            </nve-card-content>
        </nve-card>
    )
}
