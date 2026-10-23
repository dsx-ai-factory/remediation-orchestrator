// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    createContext,
    useContext,
    useMemo,
    type CSSProperties,
    type ReactNode,
} from 'react'
import './attention.css'

type FilterBarContextValue = {
    attentionTarget: string | null
}

const FilterBarContext = createContext<FilterBarContextValue>({
    attentionTarget: null,
})

/**
 * Returns true when the enclosing FilterBar's attentionTarget matches
 * the caller's filterId. Returns false when called outside any
 * FilterBar (context default is { attentionTarget: null }).
 */
export function useIsAttentionTarget(filterId: string): boolean {
    return useContext(FilterBarContext).attentionTarget === filterId
}

type FilterBarProps = {
    children: ReactNode
    attentionTarget?: string | null
    style?: CSSProperties
}

const filterBarStyle: CSSProperties = {
    display: 'flex',
    flexWrap: 'wrap',
    gap: 'var(--nve-ref-space-md)',
    alignItems: 'flex-end',
}

/**
 * Row container for filter primitives. Children wrap across rows on
 * narrow viewports and bottom-align so labels-above-inputs controls
 * line up. `attentionTarget` is forwarded via context to any nested
 * filter primitive whose id matches; primitives with an explicit
 * `needsAttention` prop opt out of the context.
 *
 * FilterBar owns container-level layout only (flex row, wrap, gap,
 * bottom-align). Children control their own size. Pass `style` to
 * override or extend the default layout.
 */
export function FilterBar({
    children,
    attentionTarget = null,
    style,
}: FilterBarProps) {
    const contextValue = useMemo(() => {
        return { attentionTarget }
    }, [attentionTarget])
    return (
        <FilterBarContext.Provider value={contextValue}>
            <div style={{ ...filterBarStyle, ...style }}>{children}</div>
        </FilterBarContext.Provider>
    )
}
