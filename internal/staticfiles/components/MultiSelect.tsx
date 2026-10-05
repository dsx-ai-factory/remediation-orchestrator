// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { ChangeEvent } from 'react'

// Typed to match the nve-combobox `style` prop (Record<string, string | number>),
// which a React CSSProperties object is not assignable to.
const multiSelectStyle: Record<string, string | number> = {
    flex: '1 1 320px',
    minWidth: 0,
    maxWidth: '640px',
}

/**
 * Controlled, generic multi-select built on the NVE combobox (a native
 * `<select multiple>` in light DOM). The consumer owns the selected list;
 * `onChange` receives the next `T[]` — callers never unpack a DOM event.
 * `getKey` maps an option to a stable string (used as the `<option>` value and
 * React key); `getLabel` is the visible text. Generic over `T` so it works for
 * any option shape without baking a domain type into the primitive.
 */
export function MultiSelect<T>({
    label,
    options,
    selected,
    onChange,
    getLabel,
    getKey,
    placeholder,
    testId,
}: {
    label: string
    options: T[]
    selected: T[]
    onChange: (next: T[]) => void
    getLabel: (option: T) => string
    getKey: (option: T) => string
    placeholder?: string
    testId?: string
}) {
    const selectedKeys = selected.map((option) => {
        return getKey(option)
    })

    function handleChange(event: ChangeEvent<HTMLSelectElement>) {
        const chosen = new Set(
            Array.from(event.target.selectedOptions, (option) => {
                return option.value
            })
        )
        onChange(
            options.filter((option) => {
                return chosen.has(getKey(option))
            })
        )
    }

    return (
        <nve-combobox data-testid={testId} style={multiSelectStyle}>
            <label>{label}</label>
            <input type="search" placeholder={placeholder} />
            <select multiple value={selectedKeys} onChange={handleChange}>
                {options.map((option) => {
                    const key = getKey(option)
                    return (
                        <option key={key} value={key}>
                            {getLabel(option)}
                        </option>
                    )
                })}
            </select>
        </nve-combobox>
    )
}
