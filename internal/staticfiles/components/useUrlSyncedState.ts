// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useEffect, useRef, useState } from 'react'
import type { Dispatch, SetStateAction } from 'react'

// Two-way binds a piece of React state to the URL: writes via `write` whenever
// the value changes, and re-reads via `read` on browser back/forward.
// `read`/`write` are held in refs so a page may pass fresh closures each render
// (e.g. ones that capture other state) without re-subscribing the popstate
// listener or churning the write effect.
//
// `read` is invoked once at mount to seed the initial value, so it must return
// the desired initial state from its first-render captures. `write` also fires
// once on mount, which is a no-op when the URL already encodes the value.
export function useUrlSyncedState<T>(
    read: () => T,
    write: (value: T) => void
): [T, Dispatch<SetStateAction<T>>] {
    const [value, setValue] = useState<T>(read)
    const readRef = useRef(read)
    const writeRef = useRef(write)
    readRef.current = read
    writeRef.current = write

    useEffect(
        function syncValueToUrl(): void {
            writeRef.current(value)
        },
        [value]
    )

    useEffect(function subscribeToPopstate(): () => void {
        function onPopstate(): void {
            setValue(readRef.current())
        }
        window.addEventListener('popstate', onPopstate)
        return function unsubscribe(): void {
            window.removeEventListener('popstate', onPopstate)
        }
    }, [])

    return [value, setValue]
}
