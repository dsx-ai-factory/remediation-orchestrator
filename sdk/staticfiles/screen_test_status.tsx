// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { createRoot } from 'react-dom/client'
import { TagsForm } from './components/TagsForm'

type TagsFormRootProps = {
    initialTags: string[]
    runID: string
    maxTags: number
}

export const TagsFormRoot = ({
    initialTags,
    runID,
    maxTags,
}: TagsFormRootProps) => {
    const writeTags = async (tags: string[]) => {
        const response = await window.maestro.fetch(
            `/screen-test/run/${runID}/tags`,
            {
                method: 'PUT',
                body: JSON.stringify({ tags }),
            }
        )
        if (!response.ok) {
            const body = await response.text().catch(() => '')
            throw new Error(
                body || `Failed to update tags (status: ${response.status})`
            )
        }
    }
    return (
        <TagsForm
            initialTags={initialTags}
            writeTagsFn={writeTags}
            maxTags={maxTags}
        />
    )
}

// mount the component to the DOM
document.addEventListener('DOMContentLoaded', () => {
    const tagsFormRoot = document.getElementById('tags-form-root')
    if (tagsFormRoot) {
        const runIDAttr = tagsFormRoot.getAttribute('data-run-id')
        const tagsAttr = tagsFormRoot.getAttribute('data-tags')
        const maxTagsAttr = tagsFormRoot.getAttribute('data-max-tags')
        if (!maxTagsAttr) {
            console.warn(
                'tags-form-root is missing data-max-tags; tag limit will not be enforced'
            )
        }
        const maxTags = parseInt(maxTagsAttr ?? '')
        let tags = []
        try {
            tags = JSON.parse(tagsAttr || '[]')
        } catch (error) {
            console.error('Error parsing tags:', error)
        }
        const root = createRoot(tagsFormRoot)
        root.render(
            <TagsFormRoot
                initialTags={tags}
                runID={runIDAttr || ''}
                maxTags={maxTags}
            />
        )
    }
})
