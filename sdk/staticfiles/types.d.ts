// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
