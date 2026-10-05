// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { CSSProperties } from 'react'
import type { TimeRangeChangeDetail } from '../webcomponents-jsx'

export type TimeRangeValue =
    | { type: 'relative'; range: string }
    | { type: 'absolute'; from: string; to: string }

type TimeRangePickerProps = {
    value: TimeRangeValue
    onChange: (value: TimeRangeValue) => void
    quickFilters?: string[]
    style?: CSSProperties
}

const DEFAULT_QUICK_FILTERS = ['1d', '3d', '7d', '14d', '30d', '90d']

const timeRangePickerStyle: CSSProperties = {
    flex: '0 0 auto',
}

/**
 * Controlled React wrapper around the `time-range-picker` custom element
 * defined in ui/webcomponents/time_range_picker.ts.
 *
 * Emits relative ranges as { type: 'relative', range: '30d' } and absolute
 * ranges as { type: 'absolute', from, to }. Callers are responsible for
 * persisting and restoring state — this component is fully controlled.
 */
export function TimeRangePicker({
    value,
    onChange,
    quickFilters = DEFAULT_QUICK_FILTERS,
    style,
}: TimeRangePickerProps) {
    function handleChange(event: CustomEvent<TimeRangeChangeDetail>) {
        const detail = event.detail
        if (detail.type === 'quick' && detail.value) {
            onChange({ type: 'relative', range: detail.value })
            return
        }
        if (detail.type === 'custom') {
            onChange({
                type: 'absolute',
                from: detail.from,
                to: detail.to,
            })
        }
    }

    return (
        <time-range-picker
            data-testid="time-range-picker"
            quick-filters={quickFilters.join(',')}
            value={value.type === 'relative' ? value.range : undefined}
            from={value.type === 'absolute' ? value.from : undefined}
            to={value.type === 'absolute' ? value.to : undefined}
            onchange={handleChange}
            style={{ ...timeRangePickerStyle, ...style }}
        />
    )
}
