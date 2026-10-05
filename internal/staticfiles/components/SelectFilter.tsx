// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { ChangeEvent, CSSProperties } from 'react'
import { useIsAttentionTarget } from './FilterBar'
import './attention.css'

type SelectFilterProps = {
    label: string
    testId: string
    value: string
    options: string[]
    placeholder: string
    onValueChange: (value: string) => void
    needsAttention?: boolean
    disabled?: boolean
    style?: CSSProperties
}

const selectFilterStyle: CSSProperties = {
    flex: '1 1 200px',
    minWidth: 0,
    maxWidth: '400px',
}

/**
 * Controlled dropdown filter. The primitive owns the underlying DOM;
 * the consumer owns the selected value. `onValueChange` receives a
 * plain string — callers never unpack a DOM event. Same contract
 * holds for all filter primitives.
 *
 * Values not found in `options` collapse to the placeholder so URL
 * round-trips survive a stale selection. Auto-disables on empty
 * `options`. Highlight is controlled by `needsAttention` when the
 * prop is provided (including `false`, which explicitly opts out of
 * FilterBar attention); when the prop is omitted, highlight falls
 * back to the enclosing FilterBar's `attentionTarget`. Pass `style`
 * to override or extend the default flex sizing.
 */
export function SelectFilter({
    label,
    testId,
    value,
    options,
    placeholder,
    onValueChange,
    needsAttention,
    disabled = false,
    style,
}: SelectFilterProps) {
    function handleChange(event: ChangeEvent<HTMLSelectElement>) {
        onValueChange(event.target.value)
    }

    const isAttentionTarget = useIsAttentionTarget(testId)
    const highlight = needsAttention ?? isAttentionTarget
    const resolvedValue = options.includes(value) ? value : ''
    const isDisabled = disabled || options.length === 0

    return (
        <nve-select
            data-testid={testId}
            className={highlight ? 'needs-attention' : undefined}
            style={{ ...selectFilterStyle, ...style }}
        >
            <label>{label}</label>
            <select
                id={testId}
                value={resolvedValue}
                onChange={handleChange}
                disabled={isDisabled}
            >
                <option value="">{placeholder}</option>
                {options.map((option) => (
                    <option key={option} value={option}>
                        {option}
                    </option>
                ))}
            </select>
        </nve-select>
    )
}
