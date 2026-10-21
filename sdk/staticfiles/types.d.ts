// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

declare module '*.css' {
    const content: string
    export default content
}

declare module 'htmx.org' {
    const htmx: any
    export default htmx
}

interface Window {
    htmx: any
}

declare module 'idiomorph/htmx' {
    export const Idiomorph: {
        defaults: {
            callbacks: {
                beforeNodeAdded: (node: Node) => boolean
                afterNodeAdded: (node: Node) => void
                beforeNodeMorphed: (oldNode: Node, newNode: Node) => boolean
                afterNodeMorphed: (oldNode: Node, newNode: Node) => void
                beforeNodeRemoved: (node: Node) => boolean
                afterNodeRemoved: (node: Node) => void
                beforeAttributeUpdated: (
                    attributeName: string,
                    node: Element,
                    mutationType: 'update' | 'remove'
                ) => boolean
            }
            [key: string]: any
        }
        morph: (target: Element, content: any, config?: any) => void
    }
}
