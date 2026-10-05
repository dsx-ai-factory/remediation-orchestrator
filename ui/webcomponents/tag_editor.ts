// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/**
 * @file This file implements a custom <tag-editor> element for managing script tags.
 *
 * The tag editor provides an interactive interface for adding and removing tags
 * with keyboard shortcuts and visual feedback.
 *
 * Example usage:
 *     <tag-editor script-id="abc123" tags='["tag1", "tag2"]' action="/api/v1/script/abc123/tags"></tag-editor>
 *
 * Attributes:
 *  - script-id: The ID of the script being edited
 *  - tags: JSON array of initial tags
 *  - action: The form action URL for submitting tag updates
 */

class TagEditor extends HTMLElement {
    private tags: string[] = []
    private originalTags: string[] = []
    private action = ''

    static get observedAttributes(): string[] {
        return ['script-id', 'data-tags', 'action']
    }

    constructor() {
        super()
        this.classList.add('block')
    }

    connectedCallback(): void {
        this.render()
    }

    attributeChangedCallback(
        name: string,
        oldValue: string | null,
        newValue: string | null
    ): void {
        if (oldValue !== newValue && newValue != null) {
            switch (name) {
                case 'data-tags':
                    // Parse as CSV: "tag1,tag2,tag3"
                    if (newValue?.trim()) {
                        this.tags = newValue
                            .split(',')
                            .map((t) => {
                                return t.trim()
                            })
                            .filter((t) => {
                                return t
                            })
                    } else {
                        this.tags = []
                    }
                    this.originalTags = [...this.tags]
                    this.render()
                    break
                case 'action':
                    this.action = newValue
                    break
            }
        }
    }

    private handleKeyDown(event: KeyboardEvent): void {
        const input = event.target! as HTMLInputElement
        if (event.key === 'Enter' || event.key === ',' || event.key === ' ') {
            event.preventDefault()
            const value = input.value.trim().replace(/,/g, '')
            if (value) {
                input.value = '' // Clear before render to prevent flash
                this.addTag(value)
            }
        } else if (event.key === 'Backspace' && input.value === '') {
            if (this.tags.length > 0) {
                this.tags.pop()
                this.render()
                // Refocus after render destroys and recreates the input
                setTimeout(() => {
                    const newInput =
                        this.querySelector<HTMLInputElement>('.tag-input')!
                    newInput.focus()
                }, 0)
            }
        } else if (event.key === 'Escape') {
            this.tags = [...this.originalTags]
            this.render()
            this.dispatchEvent(
                new CustomEvent('tag-editor-cancel', { bubbles: true })
            )
        }
    }

    private addTag(value: string): void {
        const lowerValue = value.toLowerCase()
        if (
            !this.tags.some((t) => {
                return t.toLowerCase() === lowerValue
            })
        ) {
            this.tags.push(value)
            this.render()
            // Refocus after render destroys and recreates the input
            setTimeout(() => {
                const input =
                    this.querySelector<HTMLInputElement>('.tag-input')!
                input.focus()
            }, 0)
        }
    }

    private removeTag(index: number): void {
        this.tags.splice(index, 1)
        this.render()
    }

    private handleSubmit(event: Event): void {
        event.preventDefault()

        const input = this.querySelector<HTMLInputElement>('.tag-input')
        if (input) {
            const value = input.value.trim().replace(/,/g, '')
            if (
                value &&
                !this.tags.some((t) => {
                    return t.toLowerCase() === value.toLowerCase()
                })
            ) {
                this.tags.push(value)
            }
        }

        const form = event.target! as HTMLFormElement
        form.querySelector<HTMLInputElement>('input[name="tags"]')!.value =
            this.tags.join(',')
        const formData = new FormData(form)

        window.maestro
            .fetch(this.action, {
                method: 'POST',
                body: formData,
            })
            .then(() => {
                // Reload the page to show updated tags
                window.location.reload()
            })
            .catch((err) => {
                console.error('Failed to update tags:', err)
                window.maestro.displayNotification({
                    title: 'Failed to update tags',
                    type: 'error',
                })
            })
    }

    private render(): void {
        this.innerHTML = `
            <form>
                  <div class="flex flex-wrap gap-1.5 items-center p-2 border border-gray-300 dark:border-gray-600 rounded bg-white dark:bg-gray-700 min-h-[2.5rem] focus-within:ring-2 focus-within:ring-blue-500">
                     ${this.tags
                         .map((tag, index) => {
                             return `
                         <span class="inline-flex items-center gap-1.5 px-2.5 py-1 nv-badge nv-badge--color-teal rounded-full hover:bg-teal-50 dark:hover:bg-teal-900 transition font-normal" data-testid="tag-badge">
                             <span>${this.escapeHtml(tag)}</span>
                             <button 
                                 type="button" 
                                 class="flex items-center justify-center w-4 h-4 rounded-full bg-teal-500 hover:bg-red-500 text-white cursor-pointer text-[10px] leading-none transition"
                                 data-testid="remove-tag"
                                 data-tag-index="${index}"
                                 aria-label="Remove ${this.escapeHtml(tag)}"
                             >×</button>
                         </span>
                     `
                         })
                         .join('')}
                    <input
                        type="text"
                        class="flex-1 min-w-[120px] border-none outline-none bg-transparent text-sm text-gray-900 dark:text-gray-100 placeholder-gray-400 tag-input"
                        placeholder="Add tag and press Enter..."
                        autocomplete="off"
                    />
                </div>
                <input type="hidden" name="tags" value="${this.tags.join(',')}" />
                <div class="mt-2 flex gap-2">
                    <button
                        type="submit"
                        class="text-xs bg-blue-500 text-white px-3 py-1.5 rounded hover:bg-blue-600 transition"
                    >
                        Save Tags
                    </button>
                    <button
                        type="button"
                        class="text-xs bg-gray-200 dark:bg-gray-700 text-gray-700 dark:text-gray-300 px-3 py-1.5 rounded hover:bg-gray-300 dark:hover:bg-gray-600 transition cancel-btn"
                    >
                        Cancel
                    </button>
                </div>
            </form>
        `

        // Attach event listeners
        const input = this.querySelector<HTMLInputElement>('.tag-input')!
        input.addEventListener('keydown', (e) => {
            return this.handleKeyDown(e)
        })

        const form = this.querySelector('form')
        if (form) {
            form.action = this.action
            form.addEventListener('submit', (e) => {
                return this.handleSubmit(e)
            })
        }

        const removeButtons = this.querySelectorAll('button[data-tag-index]')
        removeButtons.forEach((btn) => {
            btn.addEventListener('click', (e) => {
                e.preventDefault()
                e.stopPropagation()
                const index = parseInt(
                    (btn as HTMLElement).dataset.tagIndex ?? '0'
                )
                this.removeTag(index)
            })
        })

        const cancelBtn = this.querySelector('.cancel-btn')
        if (cancelBtn) {
            cancelBtn.addEventListener('click', (e) => {
                e.preventDefault()
                this.tags = [...this.originalTags]
                this.render()
                this.dispatchEvent(
                    new CustomEvent('tag-editor-cancel', { bubbles: true })
                )
            })
        }
    }

    private escapeHtml(text: string): string {
        const div = document.createElement('div')
        div.textContent = text
        return div.innerHTML
    }
}

// Register the custom element and export the registration function
export default function registerTagEditor(): void {
    if (!customElements.get('tag-editor')) {
        customElements.define('tag-editor', TagEditor)
    }
}
