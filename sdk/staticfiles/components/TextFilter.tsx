// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import {
    useEffect,
    useState,
    type ChangeEvent,
    type CSSProperties,
} from 'react'
import { useIsAttentionTarget } from './FilterBar'
import './attention.css'

type TextFilterProps = {
    label: string
    testId: string
    value: string
    onValueChange: (value: string) => void
    placeholder?: string
    helpText?: string
    needsAttention?: boolean
    disabled?: boolean
    debounce?: number
    style?: CSSProperties
}

const textFilterStyle: CSSProperties = {
    flex: '1 1 200px',
    minWidth: 0,
    maxWidth: '400px',
}

/**
 * Controlled text input filter. The primitive owns the underlying DOM;
 * the consumer owns the entered value. `onValueChange` receives a
 * plain string — callers never unpack a DOM event. That holds even
 * when `debounce` is set: the debounced flush fires from a timer, not
 * a DOM event, so the value-based contract is the only coherent one.
 *
 * When `debounce` is 0 (the default) `onValueChange` fires synchronously
 * on every keystroke. When `debounce` is greater than zero the input
 * tracks the user's keystrokes locally and flushes `onValueChange`
 * after that many milliseconds of idle; external updates to `value`
 * reseed the visible input. Highlight is controlled by `needsAttention`
 * when the prop is provided (including `false`, which explicitly
 * opts out of FilterBar attention); when the prop is omitted,
 * highlight falls back to the enclosing FilterBar's `attentionTarget`.
 * Pass `style` to override or extend the default flex sizing.
 */
export function TextFilter({
    label,
    testId,
    value,
    onValueChange,
    placeholder,
    helpText,
    needsAttention,
    disabled = false,
    debounce = 0,
    style,
}: TextFilterProps) {
    const [localValue, setLocalValue] = useState(value)

    useEffect(
        function syncFromParent() {
            setLocalValue(value)
        },
        [value]
    )

    useEffect(
        function flushDebounced() {
            if (debounce === 0) return
            if (localValue === value) return
            const timer = setTimeout(function fireOnValueChange() {
                onValueChange(localValue)
            }, debounce)
            return function cancel() {
                clearTimeout(timer)
            }
        },
        [localValue, debounce, value, onValueChange]
    )

    function handleChange(event: ChangeEvent<HTMLInputElement>) {
        const next = event.target.value
        setLocalValue(next)
        if (debounce === 0) {
            onValueChange(next)
        }
    }

    const isAttentionTarget = useIsAttentionTarget(testId)
    const highlight = needsAttention ?? isAttentionTarget

    return (
        <nve-input
            data-testid={testId}
            help-text={helpText || undefined}
            className={highlight ? 'needs-attention' : undefined}
            style={{ ...textFilterStyle, ...style }}
        >
            <label>{label}</label>
            <input
                id={testId}
                type="text"
                value={localValue}
                onChange={handleChange}
                placeholder={placeholder}
                disabled={disabled}
            />
        </nve-input>
    )
}
