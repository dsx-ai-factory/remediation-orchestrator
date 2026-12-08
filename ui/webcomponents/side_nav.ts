// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    NavigationLayoutPreferences,
    NavigationPreferences,
} from './navigation_preferences'
import { setupTopNavOverflow } from './top_nav'

const STORAGE_PREFIX = 'maestro.sideNav.v1'

function normalizePath(path: string): string {
    return path.replace(/\/+$/, '') || '/'
}

function initSideNav(): void {
    const panel = document.querySelector<HTMLElement>('#maestro-side-nav')
    // Login and other pages without navigation intentionally omit the panel.
    if (!panel) return

    const modules = panel.querySelector<HTMLElement>(
        'nav[aria-label="Modules"]'
    )
    const pinnedList = panel.querySelector<HTMLElement>('#pinned-pages-list')
    if (!modules || !pinnedList) {
        throw new Error('Side navigation is missing required elements')
    }

    setupSideNav(panel, modules, pinnedList)
    setupMenuPosition(panel)
    document.addEventListener(
        'maestro:ready',
        function enableMenuTransitions() {
            // Commit the restored group heights before enabling user-triggered
            // transitions, so startup never animates from the collapsed defaults.
            modules.getBoundingClientRect()
            modules.removeAttribute('data-initializing')
        },
        { once: true }
    )
}

function setupSideNav(
    panel: HTMLElement,
    modules: HTMLElement,
    pinnedList: HTMLElement
): void {
    const userId = panel.dataset.userId || 'anonymous'
    const tenantUUID = panel.dataset.tenantUuid || 'global'
    const scope = `${encodeURIComponent(userId)}:${encodeURIComponent(tenantUUID)}`
    const expandedKey = `${STORAGE_PREFIX}.expanded:${scope}`
    const moduleNavigationKey = `${STORAGE_PREFIX}.moduleNavigation:${scope}`
    const widthKey = `${STORAGE_PREFIX}.width:${encodeURIComponent(userId)}`
    const resizeHandle = panel.querySelector<
        HTMLElement & { valueAsNumber: number; min: number; max: number }
    >('#side-nav-resize')!
    const storedWidth = Number(localStorage.getItem(widthKey))
    let expandedWidth =
        Number.isFinite(storedWidth) && storedWidth > 0 ? storedWidth : 256

    let resizing = false
    let widthBeforeResize = expandedWidth

    function syncWidth(): void {
        const collapsed = panel.hasAttribute('data-collapsed')
        const maxWidth = Math.max(240, Math.min(480, window.innerWidth - 160))
        const displayWidth = Math.max(240, Math.min(maxWidth, expandedWidth))
        panel.style.setProperty('--side-nav-width', `${displayWidth}px`)
        resizeHandle.max = maxWidth
        // Keep the handle's raw position while dragging across the snap region.
        if (!resizing) {
            resizeHandle.min = 64
            resizeHandle.valueAsNumber = collapsed ? 64 : displayWidth
        }
    }

    resizeHandle.addEventListener(
        'pointerdown',
        function handleResizeStart(event) {
            if (event.isPrimary && event.button === 0) {
                resizing = true
                widthBeforeResize = expandedWidth
                resizeHandle.min = 64
            }
        },
        { capture: true }
    )
    resizeHandle.addEventListener(
        'pointercancel',
        function handleResizeCancel() {
            resizing = false
            syncWidth()
        },
        { capture: true }
    )
    resizeHandle.addEventListener('input', function handleResizeInput() {
        const width = resizeHandle.valueAsNumber
        const expanded = resizing ? width >= (64 + 240) / 2 : width > 64
        if (expanded) expandedWidth = width
        else if (resizing) expandedWidth = widthBeforeResize
        setExpanded(expanded)
    })
    resizeHandle.addEventListener('change', function handleResizeChange() {
        resizing = false
        syncWidth()
        localStorage.setItem(widthKey, String(expandedWidth))
        localStorage.setItem(
            expandedKey,
            String(!panel.hasAttribute('data-collapsed'))
        )
    })
    resizeHandle.addEventListener('toggle', function handleResizeToggle(event) {
        event.preventDefault()
        const expanded = panel.hasAttribute('data-collapsed')
        setExpanded(expanded)
        localStorage.setItem(expandedKey, String(expanded))
    })
    window.addEventListener('resize', syncWidth)
    const sourceItems = Array.from(
        modules.querySelectorAll<HTMLElement>('.side-nav-item[data-nav-path]')
    ).filter((item) => {
        return !item.closest('#pinned-pages')
    })
    const preferences =
        panel.dataset.preferencePins !== undefined
            ? new NavigationPreferences(
                  panel.dataset.preferencePins,
                  Number(panel.dataset.preferenceRevision)
              )
            : null
    let pins = preferences ? [...preferences.pins] : []
    let pinsBusy = false

    function setPinsBusy(busy: boolean): void {
        pinsBusy = busy
        pinnedList.setAttribute('aria-busy', String(busy))
        for (const button of panel.querySelectorAll<HTMLElement>(
            '.side-nav-pin'
        )) {
            button.toggleAttribute('disabled', busy || !preferences)
        }
    }

    async function savePin(path: string): Promise<void> {
        const active = document.activeElement
        const focusedPin =
            active instanceof HTMLElement && pinnedList.contains(active)
                ? active
                : null
        const previousControls = Array.from(
            pinnedList.querySelectorAll<HTMLElement>('.side-nav-pin')
        )
        const focusIndex = previousControls.indexOf(focusedPin!)
        let saved = false
        setPinsBusy(true)
        try {
            const pinned = !pins.includes(path)
            await preferences!.setPinned(path, pinned)
            pins = preferences!.pins
            renderPins()
            saved = true
        } catch (error) {
            const confirmed = preferences!.pins
            if (
                confirmed.length !== pins.length ||
                confirmed.some((pin, index) => {
                    return pin !== pins[index]
                })
            ) {
                pins = confirmed
                renderPins()
            }
            window.maestro.displayNotification({
                title: 'Could not save pinned pages',
                description: String(error),
                type: 'error',
            })
        } finally {
            setPinsBusy(false)
            if (
                focusedPin &&
                (document.activeElement === document.body ||
                    document.activeElement === focusedPin)
            ) {
                const controls = Array.from(
                    pinnedList.querySelectorAll<HTMLElement>('.side-nav-pin')
                ).filter(function visibleGroup(button) {
                    return (
                        button
                            .closest('nve-accordion')
                            ?.hasAttribute('expanded') ?? true
                    )
                })
                const unchanged = controls.find(function samePage(button) {
                    return (
                        button.closest<HTMLElement>('.side-nav-item')?.dataset
                            .navPath === path
                    )
                })
                const target = saved
                    ? controls[Math.min(focusIndex, controls.length - 1)]
                    : unchanged
                const stable = panel.querySelector<HTMLElement>(
                    '[popovertarget="user-menu"]'
                )!
                const destination = target ?? stable
                destination.focus()
            }
        }
    }

    function setExpanded(expanded: boolean): void {
        panel.toggleAttribute('data-collapsed', !expanded)
        syncWidth()
    }

    function activeSourcePath(): string | null {
        const currentPath = normalizePath(window.location.pathname)
        let bestPath: string | null = null
        let bestLength = -1
        for (const item of sourceItems) {
            const link = item.querySelector<HTMLAnchorElement>('a[href]')
            if (!link || !item.dataset.navPath) continue
            const url = new URL(link.href, window.location.href)
            if (url.origin !== window.location.origin) continue
            const path = normalizePath(url.pathname)
            const isMatch =
                currentPath === path ||
                (path !== '/' && currentPath.startsWith(`${path}/`))
            if (isMatch && path.length > bestLength) {
                bestPath = item.dataset.navPath
                bestLength = path.length
            }
        }
        return bestPath
    }

    function markActive(activePath: string | null): void {
        const allItems = [
            ...sourceItems,
            ...document.querySelectorAll<HTMLElement>(
                '#maestro-top-nav .top-nav-item'
            ),
            ...pinnedList.querySelectorAll<HTMLElement>('.side-nav-item'),
        ]
        for (const item of allItems) {
            const link = item.querySelector<HTMLAnchorElement>('a[href]')
            const active =
                activePath !== null && item.dataset.navPath === activePath
            item.classList.toggle('side-nav-active', active)
            const button = link?.closest('nve-button, nve-menu-item')
            button?.toggleAttribute('selected', active)
            if (active) {
                button?.setAttribute('current', 'page')
            } else {
                button?.removeAttribute('current')
            }
            if (active) {
                link?.setAttribute('aria-current', 'page')
            } else {
                link?.removeAttribute('aria-current')
            }
        }
    }

    function revealActivePage(): void {
        const activePath = activeSourcePath()
        const selectedModule = sessionStorage.getItem(moduleNavigationKey)
        if (selectedModule !== activePath) {
            sessionStorage.removeItem(moduleNavigationKey)
        }
        // Pins already expose the current page. Only reveal their module when
        // the user explicitly navigates through that module's own link.
        if (
            activePath &&
            pins.includes(activePath) &&
            selectedModule !== activePath
        )
            return
        for (const item of sourceItems) {
            if (item.dataset.navPath !== activePath) continue
            let group = item.closest('nve-accordion')
            while (group) {
                group.setAttribute('expanded', '')
                group = group.parentElement?.closest('nve-accordion') ?? null
            }
        }
    }

    function updatePinButton(
        button: HTMLElement,
        pinned: boolean,
        label: string
    ): void {
        const action = `${pinned ? 'Unpin' : 'Pin'} ${label}`
        button.setAttribute('aria-label', action)
        button.setAttribute('title', action)
        button.setAttribute('aria-pressed', String(pinned))
    }

    function renderPins(): void {
        const available = new Map<string, HTMLElement>()
        for (const item of sourceItems) {
            const path = item.dataset.navPath
            if (path && !available.has(path)) available.set(path, item)
            const button = item.querySelector<HTMLElement>('.side-nav-pin')
            if (button) {
                updatePinButton(
                    button,
                    Boolean(path && pins.includes(path)),
                    item.dataset.navLabel || ''
                )
            }
        }

        const labelCounts = new Map<string, number>()
        for (const path of pins) {
            const source = available.get(path)
            if (!source) continue
            const label = source.dataset.navLabel || path
            labelCounts.set(label, (labelCounts.get(label) || 0) + 1)
        }

        const unavailableExpanded = pinnedList
            .querySelector('.side-nav-unavailable')
            ?.hasAttribute('expanded')
        pinnedList.replaceChildren()
        for (const path of pins) {
            const source = available.get(path)
            const sourceLink =
                source?.querySelector<HTMLAnchorElement>('a[href]')
            if (!source || !sourceLink) continue

            let label =
                source.dataset.navLabel ||
                sourceLink.textContent?.trim() ||
                path
            if ((labelCounts.get(label) || 0) > 1) {
                const parents: string[] = []
                let group = source.closest('section.side-nav-section')
                while (group) {
                    const headingID = group.getAttribute('aria-labelledby')
                    const heading =
                        headingID && document.getElementById(headingID)
                    if (heading) parents.unshift(heading.textContent!.trim())
                    group =
                        group.parentElement?.closest(
                            'section.side-nav-section'
                        ) ?? null
                }
                label = [...parents, label].join(' / ')
            }
            const row = document.createElement('div')
            row.className =
                'side-nav-item side-nav-pinned-item group flex min-w-0 items-center'
            row.dataset.navPath = path

            const link = document.createElement('a')
            link.className = 'flex min-w-0 flex-1 items-center gap-2'
            // Keep the relative URL so the page's tenant link handler can add
            // the selected tenant to pinned links just as it does for modules.
            link.setAttribute('href', sourceLink.getAttribute('href')!)
            const iconName = source.dataset.navIcon
            if (iconName) {
                const icon = document.createElement('nve-icon')
                icon.setAttribute('name', iconName)
                icon.setAttribute('size', 'sm')
                link.append(icon)
            }
            const text = document.createElement('span')
            text.textContent = label
            link.append(text)
            const navigationButton = document.createElement('nve-button')
            navigationButton.className = 'side-nav-link'
            navigationButton.setAttribute('container', 'flat')
            navigationButton.setAttribute('size', 'sm')
            navigationButton.append(link)
            row.append(navigationButton)

            const button = document.createElement('nve-icon-button')
            button.className = 'side-nav-pin'
            button.setAttribute('role', 'button')
            button.setAttribute('type', 'button')
            button.setAttribute('container', 'flat')
            button.setAttribute('icon-name', 'pin')
            button.setAttribute('size', 'sm')
            updatePinButton(button, true, label)
            row.append(button)
            pinnedList.append(row)
        }

        const unavailable = pins.filter(function unavailablePath(path) {
            return !available.has(path)
        })
        if (unavailable.length) {
            const group = document.createElement('nve-accordion')
            group.setAttribute('container', 'flat')
            group.className = 'side-nav-unavailable'
            if (unavailableExpanded) group.setAttribute('expanded', '')
            const header = document.createElement('nve-accordion-header')
            const heading = document.createElement('h3')
            heading.setAttribute('slot', 'prefix')
            heading.setAttribute('nve-text', 'body sm muted')
            heading.textContent = `Unavailable pages (${unavailable.length})`
            header.append(heading)
            group.append(header)
            const content = document.createElement('nve-accordion-content')
            for (const path of unavailable) {
                const row = document.createElement('div')
                row.className = 'side-nav-item flex min-w-0 items-center gap-2'
                row.dataset.navPath = path
                const label = document.createElement('span')
                label.className = 'min-w-0 flex-1 break-all'
                label.setAttribute('nve-text', 'body sm muted')
                label.textContent = path
                row.append(label)
                const button = document.createElement('nve-icon-button')
                button.className = 'side-nav-pin'
                button.setAttribute('role', 'button')
                button.setAttribute('icon-name', 'cancel')
                button.setAttribute('container', 'flat')
                button.setAttribute('size', 'sm')
                button.setAttribute(
                    'aria-label',
                    `Remove unavailable pin ${path}`
                )
                row.append(button)
                content.append(row)
            }
            group.append(content)
            pinnedList.append(group)
        }
        markActive(activeSourcePath())
    }

    function handlePinClick(event: Event): void {
        const target = event.target
        if (!(target instanceof Element)) return
        const button = target.closest<HTMLElement>('.side-nav-pin')
        if (!button) return
        const path =
            button.closest<HTMLElement>('.side-nav-item')?.dataset.navPath
        if (!path) return
        event.preventDefault()
        event.stopPropagation()

        if (pinsBusy || !preferences) return
        void savePin(path)
    }

    function handleNavigationClick(event: MouseEvent): void {
        if (
            event.defaultPrevented ||
            event.button !== 0 ||
            event.metaKey ||
            event.ctrlKey ||
            event.shiftKey ||
            event.altKey
        )
            return
        const target = event.target
        if (!(target instanceof Element)) return
        const link = target.closest<HTMLAnchorElement>('a[href]')
        if (!link || (link.target && link.target !== '_self')) return
        const path =
            link.closest<HTMLElement>('.side-nav-item')?.dataset.navPath
        if (!path) return
        if (pinnedList.contains(link)) {
            sessionStorage.removeItem(moduleNavigationKey)
        } else {
            sessionStorage.setItem(moduleNavigationKey, path)
        }
    }

    setExpanded(localStorage.getItem(expandedKey) !== 'false')
    renderPins()
    revealActivePage()
    setPinsBusy(pinsBusy)
    modules.addEventListener('click', handlePinClick)
    pinnedList.addEventListener('click', handlePinClick)
    modules.addEventListener('click', handleNavigationClick, { capture: true })
    window.addEventListener('popstate', function handlePopState() {
        markActive(activeSourcePath())
        revealActivePage()
    })
}

function setupMenuPosition(panel: HTMLElement): void {
    const page = panel.closest<HTMLElement>('nve-page')
    const topNav = document.querySelector<HTMLElement>('#maestro-top-nav')
    const selector = document.querySelector<HTMLSelectElement>('#menu-position')
    const profileMenu = document.querySelector<HTMLElement>('#user-menu')
    const profileButton = document.querySelector<HTMLElement>(
        '[popovertarget="user-menu"]'
    )
    if (!page || !topNav || !selector || !profileMenu || !profileButton) {
        throw new Error('Menu position controls are missing')
    }

    // Move the shared navigation controls, but keep the settings popup mounted:
    // reconnecting its nested selects can reopen their popovers without anchors.
    const controls = ['brand', 'context', 'profile'].map(
        function findControl(name) {
            const element = document.querySelector<HTMLElement>(`#nav-${name}`)
            const topParent = document.querySelector<HTMLElement>(
                `#top-nav-${name}`
            )
            const sideParent = element?.parentElement
            if (!element || !topParent || !sideParent) {
                throw new Error(`Navigation ${name} control is missing`)
            }
            return {
                element,
                topParent,
                sideParent,
                nextSibling: element.nextSibling,
            }
        }
    )
    const refreshOverflow = setupTopNavOverflow(topNav)
    const preferences = new NavigationLayoutPreferences(
        panel.dataset.preferenceLayout!,
        Number(panel.dataset.layoutRevision)
    )

    function applyPosition(position: 'top' | 'side'): void {
        const isTop = position === 'top'
        page!.dataset.menuPosition = position
        if (isTop) profileButton!.removeAttribute('size')
        else profileButton!.setAttribute('size', 'sm')
        for (const popover of document.querySelectorAll<HTMLElement>(
            ':popover-open'
        )) {
            if (
                popover === profileMenu ||
                panel.contains(popover) ||
                topNav!.contains(popover)
            )
                popover.hidePopover()
        }
        for (const {
            element,
            topParent,
            sideParent,
            nextSibling,
        } of controls) {
            if (isTop) topParent.append(element)
            else sideParent.insertBefore(element, nextSibling)
        }
        panel.hidden = isTop
        topNav!.hidden = !isTop
        if (isTop) {
            panel.removeAttribute('slot')
            topNav!.setAttribute('slot', 'header')
        } else {
            topNav!.removeAttribute('slot')
            panel.setAttribute('slot', 'left-aside')
        }
        profileMenu!.setAttribute('position', isTop ? 'bottom' : 'top')
        profileMenu!.setAttribute('alignment', isTop ? 'end' : 'start')
        selector!.value = position
        refreshOverflow()
    }

    applyPosition(preferences.position)
    selector.addEventListener(
        'change',
        async function handleMenuPositionChange() {
            const position = selector.value === 'top' ? 'top' : 'side'
            selector.disabled = true
            try {
                await preferences.setPosition(position)
                applyPosition(preferences.position)
                profileButton.focus()
            } catch (error) {
                applyPosition(preferences.position)
                window.maestro.displayNotification({
                    title: 'Could not save menu position',
                    description: String(error),
                    type: 'error',
                })
            } finally {
                selector.disabled = false
            }
        }
    )
}

export default function registerSideNav(): void {
    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', initSideNav, {
            once: true,
        })
    } else {
        initSideNav()
    }
}
