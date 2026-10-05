// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useCallback, useEffect, useRef } from 'react'

type FetchHandlers<T> = {
    onData: (data: T) => void
    onError: (message: string) => void
}

// Runs fetches that supersede each other: each `run` aborts the previous
// in-flight request, and the controller is aborted on unmount. Results from a
// superseded or unmounted request are dropped via the aborted-signal guard,
// and AbortError rejections are swallowed rather than surfaced as errors.
// `abort` is exposed for callers that need to cancel an in-flight request
// before the next `run` (e.g. a debounced effect cancelling on input change).
export function useAbortableFetch(): {
    run: <T>(
        fetcher: (signal: AbortSignal) => Promise<T>,
        handlers: FetchHandlers<T>
    ) => void
    abort: () => void
} {
    const abortRef = useRef<AbortController | null>(null)

    const run = useCallback(function run<T>(
        fetcher: (signal: AbortSignal) => Promise<T>,
        handlers: FetchHandlers<T>
    ): void {
        abortRef.current?.abort()
        const ctrl = new AbortController()
        abortRef.current = ctrl
        fetcher(ctrl.signal)
            .then(function onResolve(data: T): void {
                if (ctrl.signal.aborted) return
                handlers.onData(data)
            })
            .catch(function onReject(err: unknown): void {
                if (ctrl.signal.aborted) return
                if (err instanceof DOMException && err.name === 'AbortError') {
                    return
                }
                handlers.onError(
                    err instanceof Error ? err.message : String(err)
                )
            })
    }, [])

    const abort = useCallback(function abort(): void {
        abortRef.current?.abort()
    }, [])

    useEffect(function abortInFlightOnUnmount(): () => void {
        return function cleanup(): void {
            abortRef.current?.abort()
        }
    }, [])

    return { run, abort }
}
