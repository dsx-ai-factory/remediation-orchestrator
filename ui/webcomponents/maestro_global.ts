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
    useSharedTooltip,
    refreshSharedTooltips,
    type UseSharedTooltipOptions,
} from './shared-tooltips'
import {
    useSharedDropdown,
    refreshSharedDropdowns,
    type UseSharedDropdownOptions,
} from './shared-dropdown'
import { Table } from './table'
import { pluralize } from './english-utils'
import { platform } from './platform-utils'
import {
    startBulkOperation,
    startBulkProgress,
    type BulkProgressConfig,
    type StartBulkOperationOptions,
} from './bulk_progress'
import { ampli, type Ampli } from './ampli'
import { tenantFetch, navigate } from './tenant_fetch'
import type {
    DisplayModal,
    DisplayModalOptions,
    ModalResult,
} from './modal_types'

// Matches --nve-ref-animation-duration-200 from @nvidia-elements/themes
const DIALOG_FADE_OUT_DURATION_MS = 200

type NotificationType = 'success' | 'warning' | 'error' | 'info'

type DisplayNotificationOptions = {
    title: string
    description?: string
    link?: { text: string; href: string }
    type?: NotificationType
}

type DisplayErrorOptions = {
    title: string
    error?: Error
}

declare global {
    interface Window {
        maestro: {
            DIALOG_FADE_OUT_DURATION_MS: number
            displayNotification: (options: DisplayNotificationOptions) => void
            displayError: (options: DisplayErrorOptions) => void
            displayModal: DisplayModal
            startBulkOperation: (
                options: StartBulkOperationOptions
            ) => Promise<void>
            copyToClipboard: (text: string) => Promise<void>
            fetch: typeof tenantFetch
            navigate: (rawUrl: string) => string
            useSharedTooltip: (options: UseSharedTooltipOptions) => void
            useSharedDropdown: (options: UseSharedDropdownOptions) => void
            refreshSharedTooltips: () => void
            refreshSharedDropdowns: () => void
            pluralize: (str: string, count: number) => string
            Table: typeof Table
            platform: typeof platform
            startBulkProgress: (config: BulkProgressConfig) => void
            ampli: Ampli
            resolveSlurmNodeBulkOperation?: (
                operation: string,
                selectedRows: { id: string; secondary: string }[],
                pageConfig: {
                    temporalUIBasePath: string
                    tableId: string
                }
            ) => Promise<void>
        }
    }
}

const STATUS_MAP: Record<NotificationType, string> = {
    success: 'success',
    warning: 'warning',
    error: 'danger',
    info: 'accent',
}

function displayNotification({
    title,
    description,
    link,
    type = 'info',
}: DisplayNotificationOptions): void {
    const group = document.getElementById('global-notifications')
    if (!group) {
        return
    }
    group.hidden = false

    const notification = document.createElement('nve-notification')
    notification.setAttribute('status', STATUS_MAP[type] || 'accent')
    notification.setAttribute('position', 'bottom')
    notification.setAttribute('alignment', 'end')
    notification.setAttribute('close-timeout', '3500')
    notification.classList.add('fade-in')

    const titleEl = document.createElement('h3')
    titleEl.setAttribute('nve-text', 'label')
    titleEl.textContent = title
    notification.appendChild(titleEl)

    if (description || link) {
        const bodyEl = document.createElement('p')
        bodyEl.setAttribute('nve-text', 'body')
        if (description) {
            bodyEl.textContent = description
        }
        if (link) {
            if (description) {
                bodyEl.append(' ')
            }
            const anchor = document.createElement('a')
            anchor.href = link.href
            anchor.textContent = link.text
            bodyEl.appendChild(anchor)
        }
        notification.appendChild(bodyEl)
    }

    notification.addEventListener(
        'close',
        () => {
            notification.classList.remove('fade-in')
            notification.classList.add('fade-out')
            notification.addEventListener(
                'animationend',
                () => {
                    notification.remove()
                    if (!group.children.length) {
                        group.hidden = true
                    }
                },
                { once: true }
            )
        },
        { once: true }
    )
    group.prepend(notification)
}

function displayError({ title, error }: DisplayErrorOptions): void {
    displayNotification({ title, description: error?.message, type: 'error' })
}

async function copyToClipboard(text: string): Promise<void> {
    try {
        await navigator.clipboard.writeText(text)
        displayNotification({ title: 'Copied to clipboard', type: 'success' })
    } catch (err) {
        displayError({
            title: 'Failed to copy to clipboard',
            error: err instanceof Error ? err : new Error(String(err)),
        })
    }
}

function displayModal<T = void>({
    title,
    content,
    formContent,
    showSubmitErrors = false,
    isSubmitEnabled,
    buttons = [],
    cancelLabel = 'Cancel',
    onSubmit,
}: DisplayModalOptions<T>): Promise<ModalResult<T>> {
    if (isSubmitEnabled && !formContent) {
        throw new Error('isSubmitEnabled requires formContent')
    }

    return new Promise((resolve) => {
        // Create unique IDs
        const dialogId = `maestro-modal-${Date.now()}`
        const formId = `${dialogId}-form`

        // Create dialog element
        const dialog = document.createElement('nve-dialog')
        dialog.id = dialogId
        dialog.setAttribute('modal', '')
        dialog.setAttribute('closable', '')

        // Header
        const header = document.createElement('nve-dialog-header')
        const titleEl = document.createElement('h3')
        titleEl.setAttribute('nve-text', 'heading semibold')
        titleEl.textContent = title
        header.appendChild(titleEl)
        dialog.appendChild(header)

        // Body container with content and form
        let formEl: HTMLFormElement | null = null
        let submitErrorEl: HTMLElement | null = null
        if (content || formContent || showSubmitErrors) {
            const bodyEl = document.createElement('div')
            bodyEl.setAttribute('nve-layout', 'column gap:md align:stretch')

            // Content
            if (content) {
                bodyEl.insertAdjacentHTML('beforeend', content)
            }

            // Form content
            if (formContent) {
                formEl = document.createElement('form')
                formEl.id = formId
                formEl.setAttribute('nve-layout', 'column gap:md align:stretch')
                formEl.style.width = '100%'
                formEl.innerHTML = formContent
                bodyEl.appendChild(formEl)
            }

            if (showSubmitErrors) {
                submitErrorEl = document.createElement('nve-alert')
                submitErrorEl.setAttribute('role', 'alert')
                submitErrorEl.setAttribute('status', 'danger')
                submitErrorEl.hidden = true
                bodyEl.appendChild(submitErrorEl)
            }

            dialog.appendChild(bodyEl)
        }

        function clearSubmitError() {
            if (!submitErrorEl) return
            submitErrorEl.textContent = ''
            submitErrorEl.hidden = true
        }

        function showSubmitError(error: unknown) {
            if (!submitErrorEl) return
            submitErrorEl.textContent =
                error instanceof Error ? error.message : String(error)
            submitErrorEl.hidden = false
        }

        function collectForm(): Record<string, string> {
            if (!formEl) {
                throw new Error('modal form is not initialized')
            }
            const form: Record<string, string> = {}
            const inputs = dialog.querySelectorAll(
                'input[name], textarea[name], select[name]'
            )
            inputs.forEach((input) => {
                const el = input as HTMLInputElement
                if (el.type === 'checkbox' || el.type === 'radio') {
                    if (el.checked) form[el.name] = el.value || 'on'
                } else {
                    form[el.name] = el.value
                }
            })
            return form
        }

        function updateSubmitAvailability() {
            if (!formEl || !isSubmitEnabled || submitting) return
            const enabled = isSubmitEnabled(collectForm())
            dialog
                .querySelectorAll<HTMLElement>(
                    'nve-dialog-footer nve-button[type="submit"]'
                )
                .forEach((btn) => {
                    btn.toggleAttribute('disabled', !enabled)
                })
        }

        let submitting = false

        function setLoading(loading: boolean) {
            dialog
                .querySelectorAll<HTMLElement>('nve-dialog-footer nve-button')
                .forEach((btn) => {
                    if (loading) btn.setAttribute('disabled', '')
                    else btn.removeAttribute('disabled')
                })
            dialog
                .querySelectorAll<HTMLElement>(
                    'nve-dialog-footer nve-button[container="solid"]'
                )
                .forEach((btn) => {
                    if (loading) {
                        const label = btn.firstChild
                        if (label) {
                            const span = document.createElement('span')
                            span.style.visibility = 'hidden'
                            span.textContent = label.textContent
                            btn.replaceChild(span, label)
                        }
                        const ring = document.createElement('nve-progress-ring')
                        ring.setAttribute('size', 'sm')
                        ring.style.position = 'absolute'
                        btn.style.position = 'relative'
                        btn.style.display = 'inline-flex'
                        btn.style.alignItems = 'center'
                        btn.style.justifyContent = 'center'
                        btn.appendChild(ring)
                    } else {
                        btn.querySelector('nve-progress-ring')?.remove()
                        const span = btn.querySelector('span')
                        if (span) {
                            btn.textContent = span.textContent
                        }
                        btn.style.position = ''
                        btn.style.display = ''
                        btn.style.alignItems = ''
                        btn.style.justifyContent = ''
                    }
                })
            if (loading) dialog.removeAttribute('closable')
            else dialog.setAttribute('closable', '')
            if (!loading) updateSubmitAvailability()
        }

        // Footer with buttons
        if (buttons.length > 0) {
            const footer = document.createElement('nve-dialog-footer')

            // Cancel button
            const cancelBtn = document.createElement('nve-button')
            cancelBtn.setAttribute('type', 'button')
            cancelBtn.setAttribute('container', 'flat')
            cancelBtn.textContent = cancelLabel
            cancelBtn.addEventListener('click', () => {
                dialog.hidePopover()
                resolve({ confirmed: false, form: {} })
            })
            footer.appendChild(cancelBtn)

            // Action buttons
            for (const btn of buttons) {
                const button = document.createElement('nve-button')
                button.setAttribute('container', 'solid')
                if (btn.color === 'danger') {
                    button.setAttribute('interaction', 'destructive')
                } else if (btn.color === 'warning') {
                    button.setAttribute('interaction', 'emphasis')
                } else if (btn.color === 'brand') {
                    button.setAttribute('interaction', 'emphasis')
                }
                button.textContent = btn.label

                // If there's a form, use form submission for validation
                if (formEl) {
                    button.setAttribute('type', 'submit')
                    button.setAttribute('form', formId)
                } else {
                    button.setAttribute('type', 'button')
                    button.addEventListener('click', async () => {
                        if (submitting) return
                        const form: Record<string, string> = {}
                        if (onSubmit) {
                            submitting = true
                            clearSubmitError()
                            setLoading(true)
                            try {
                                const result = await onSubmit(form)
                                ampli.modalSumitted({ 'Modal Title': title })
                                // Ignore completion after the user dismisses the dialog.
                                if (!dialog.isConnected) return
                                dialog.hidePopover()
                                resolve({
                                    confirmed: true,
                                    form,
                                    result,
                                })
                            } catch (err) {
                                showSubmitError(err)
                                ampli.modalError({
                                    'Modal Title': title,
                                    error: String(err),
                                })
                                submitting = false
                                setLoading(false)
                            }
                        } else {
                            ampli.modalSumitted({ 'Modal Title': title })
                            dialog.hidePopover()
                            resolve({ confirmed: true, form })
                        }
                    })
                }
                footer.appendChild(button)
            }

            dialog.appendChild(footer)
        }

        if (formEl && isSubmitEnabled) {
            formEl.addEventListener('input', updateSubmitAvailability)
            updateSubmitAvailability()
        }

        // Handle form submission
        if (formEl) {
            formEl.addEventListener('submit', async (e) => {
                e.preventDefault()

                const form = collectForm()
                if (isSubmitEnabled && !isSubmitEnabled(form)) return
                if (onSubmit) {
                    if (submitting) return
                    submitting = true
                    clearSubmitError()
                    setLoading(true)
                    try {
                        const result = await onSubmit(form)
                        ampli.modalSumitted({ 'Modal Title': title })
                        // Ignore completion after the user dismisses the dialog.
                        if (!dialog.isConnected) return
                        dialog.hidePopover()
                        resolve({ confirmed: true, form, result })
                    } catch (err) {
                        showSubmitError(err)
                        ampli.modalError({
                            'Modal Title': title,
                            error: String(err),
                        })
                        submitting = false
                        setLoading(false)
                    }
                } else {
                    ampli.modalSumitted({ 'Modal Title': title })
                    dialog.hidePopover()
                    resolve({ confirmed: true, form })
                }
            })
        }

        // Clean up on close (check target to avoid tooltip close events bubbling up)
        dialog.addEventListener('close', (e) => {
            if (e.target === dialog) dialog.remove()
        })

        // Add to DOM and show (use global-dialogs container so notifications appear above)
        const dialogsContainer = document.getElementById('global-dialogs')
        if (!dialogsContainer) {
            throw new Error('global-dialogs container not found')
        }

        // Keep hidden through initialization, then open explicitly so NVE does not
        // choose popover="manual" and close the dialog on its next update.
        dialog.hidden = true
        dialogsContainer.appendChild(dialog)

        requestAnimationFrame(async () => {
            await (dialog as HTMLElement & { updateComplete: Promise<boolean> })
                .updateComplete
            if (!dialog.isConnected) return
            dialog.hidden = false
            dialog.showPopover()
            ampli.modalOpened({ 'Modal Title': title })

            // Focus first input if present
            requestAnimationFrame(() => {
                const firstInput = dialog.querySelector<HTMLInputElement>(
                    'input, textarea, select'
                )
                if (firstInput) {
                    firstInput.focus()
                }
            })
        })
    })
}

export default function init(): void {
    window.maestro = {
        DIALOG_FADE_OUT_DURATION_MS,
        displayNotification,
        displayError,
        displayModal,
        startBulkOperation,
        copyToClipboard,
        fetch: tenantFetch,
        navigate,
        useSharedTooltip,
        useSharedDropdown,
        refreshSharedTooltips,
        refreshSharedDropdowns,
        pluralize,
        Table,
        platform,
        startBulkProgress,
        ampli,
    }

    // Refresh shared tooltips after HTMX content swaps
    // This ensures dynamically added elements with popovertarget work correctly
    // this is a bit of a hack, as it doesn't cover popover targets added by JavaScript.
    // however, we don't really do much of that right now, so this should work for now
    document.addEventListener('htmx:afterSettle', () => {
        refreshSharedTooltips()
    })
}
