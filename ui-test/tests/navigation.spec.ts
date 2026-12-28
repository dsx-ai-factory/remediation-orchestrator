// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot, withUserEmail } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'
import { withExpectedConsoleErrors } from '@/utils/expect-console-errors'
import type { Page, TestInfo } from '@playwright/test'

const NAVIGATION_TENANT_ID_KEY = 'NAVIGATION_TENANT_ID'
const NAVIGATION_TENANT_DISPLAY_NAME_KEY = 'NAVIGATION_TENANT_DISPLAY_NAME'
const RECENT_TENANT_UUIDS_STORAGE_KEY = 'maestro.recentTenantUUIDs.v1'

function navigationUserEmail(testInfo: TestInfo): string {
    return `navigation-${testInfo.testId}-${testInfo.retry}-${testInfo.repeatEachIndex}@example.test`
}

test.beforeEach(async ({ page }, testInfo) => {
    await withUserEmail(page, navigationUserEmail(testInfo))
})

function modulesNav(page: Page) {
    return page.getByRole('navigation', { name: 'Modules', exact: true })
}

function moduleSection(page: Page, label: string) {
    return modulesNav(page).getByRole('region', { name: label, exact: true })
}

async function expectSectionLinks(
    page: Page,
    label: string,
    links: { label: string; href: string }[],
    expectedLinkCount = links.length
) {
    const section = moduleSection(page, label)
    if (
        (await section
            .locator('nve-accordion')
            .first()
            .getAttribute('expanded')) === null
    ) {
        await section.getByRole('heading', { name: label, exact: true }).click()
    }
    const actualLinks = section.getByRole('link')
    await expect.soft(actualLinks).toHaveCount(expectedLinkCount)

    for (const [idx, expectedLink] of links.entries()) {
        const actualLink = actualLinks.nth(idx)
        await expect.soft(actualLink).toHaveText(expectedLink.label)
        const href = expectedLink.href.startsWith('/swagger/')
            ? expectedLink.href
            : `${expectedLink.href}?tenant=default`
        await expect.soft(actualLink).toHaveAttribute('href', href)
    }
}

test('UIRegistry navigation renders, orders, and navigates correctly', async ({
    page,
}, testInfo) => {
    await page.goto('/script')
    await expectPageHeader(page)
    const productLink = page.getByRole('link', {
        name: 'Remediation Orchestrator',
        exact: true,
    })
    await expect.soft(productLink).toBeVisible()
    await expect.soft(productLink.locator('svg, img')).toHaveCount(0)

    await test.step('Break/Fix section has correct items', async () => {
        await expectSectionLinks(page, 'Break/Fix', [
            { label: 'Nodes in Break/Fix', href: '/monitor' },
            {
                label: 'Host Determination',
                href: '/insights/host-determination',
            },
            { label: 'History Events', href: '/history' },
            { label: 'History Analytics', href: '/history/analytics' },
            { label: 'Maintenance', href: '/workflows/maintenance' },
        ])
    })

    await test.step('Slurm section filters Racks', async () => {
        await expectSectionLinks(page, 'Slurm', [
            { label: 'Nodes', href: '/slurm/nodes' },
        ])
        await expect
            .soft(
                moduleSection(page, 'Slurm').getByRole('link', {
                    name: 'Racks',
                })
            )
            .toHaveCount(0)
    })

    await test.step('Navigation route locations are preserved', async () => {
        await expectSectionLinks(page, 'Automation', [
            { label: 'Scripts', href: '/script' },
            { label: 'Workflow Management', href: '/workflows' },
            { label: 'Workflow Runs', href: '/indexer/workflow_runs' },
            { label: 'Schedules', href: '/workflows/schedules' },
            { label: 'REPL Console', href: '/debug/repl' },
        ])
        await expectSectionLinks(page, 'Docs', [
            { label: 'Module Docs', href: '/docs' },
            { label: 'API Docs', href: '/swagger/index.html' },
        ])

        const screenTests = moduleSection(page, 'Screen Tests')
        await screenTests
            .getByRole('heading', { name: 'Screen Tests', exact: true })
            .click()
        await expect
            .soft(screenTests.getByRole('link', { name: 'Sniff Coverage' }))
            .toHaveAttribute(
                'href',
                '/screen-test/sniff-coverage?tenant=default'
            )
        await expect
            .soft(page.getByRole('button', { name: 'Monitor', exact: true }))
            .toHaveCount(0)

        await expectSectionLinks(page, 'Kubernetes', [
            { label: 'Nodes', href: '/kubernetes/nodes' },
            { label: 'Domains', href: '/kubernetes/domains' },
        ])

        await expectSectionLinks(page, 'Dashboards', [
            { label: 'Operator Dashboard', href: '/dashboards/operator' },
            { label: 'Agent Dashboard', href: '/dashboards/agents' },
        ])

        const systemLinks = [
            { label: 'Agents', href: '/system/agents' },
            { label: 'Node Registry', href: '/system/noderegistry' },
            { label: 'Feature Flags', href: '/system/feature-flags' },
            { label: 'Signal Store', href: '/system/signals' },
        ]
        await expectSectionLinks(page, 'System', systemLinks)
    })

    await test.step('UIRegistry nav items appear in correct order', async () => {
        const navLabels = (
            await modulesNav(page)
                .getByRole('heading', { level: 2 })
                .allTextContents()
        ).map(function trimLabel(label) {
            return label.trim()
        })

        const breakfixIdx = navLabels.findIndex(function findBreakFix(t) {
            return t.includes('Break/Fix')
        })
        const slurmIdx = navLabels.findIndex(function findSlurm(t) {
            return t.includes('Slurm')
        })
        const automationIdx = navLabels.findIndex(function findAutomation(t) {
            return t.includes('Automation')
        })

        expect.soft(breakfixIdx).toBeGreaterThanOrEqual(0)
        expect.soft(slurmIdx).toBeGreaterThan(breakfixIdx)
        expect.soft(automationIdx).toBeGreaterThan(slurmIdx)

        expect.soft(navLabels.at(-1)).toBe('System')
    })

    await test.step('History nav link navigates to the correct page', async () => {
        await moduleSection(page, 'Break/Fix')
            .getByRole('link', { name: 'History Events' })
            .click()

        await expect.soft(page).toHaveURL(/\/history/)
        await expectPageHeader(page)
        const lastUpdated = page.getByText(/^Last updated:/)
        await expect.soft(lastUpdated).toHaveCount(1)
        await expect.soft(lastUpdated).toContainText('Last updated:')
        const comparisonOptions = {
            hide: [lastUpdated],
        }
        await takeScreenshot(
            page,
            testInfo,
            'screenshot',
            true,
            comparisonOptions
        )
        await page.setViewportSize({ width: 768, height: 1024 })
        await takeScreenshot(
            page,
            testInfo,
            'navigation-narrow',
            true,
            comparisonOptions
        )
    })
})

test('sidebar can collapse and reopen', async ({ page }, testInfo) => {
    await page.goto('/script')
    const sidebar = page.getByRole('complementary', { name: 'Side navigation' })
    const resizeHandle = page.getByTestId('side-nav-resize')

    await expect.soft(sidebar).not.toHaveAttribute('data-collapsed')
    await resizeHandle.dblclick()
    await expect.soft(sidebar).toHaveAttribute('data-collapsed', '')
    await expect.soft(modulesNav(page)).toBeHidden()
    await takeScreenshot(page, testInfo, 'collapsed-sidebar-handle')
    const profileButton = page.getByRole('button', {
        name: 'Profile and settings',
    })
    await expect.soft(profileButton).toBeInViewport()
    await profileButton.click()
    await expect
        .soft(page.getByRole('combobox', { name: 'Theme' }))
        .toBeInViewport()
    await expect
        .soft(page.getByRole('combobox', { name: 'Timezone' }))
        .toBeInViewport()
    await page.keyboard.press('Escape')

    await test.step('Collapsed logo follows the selected theme', async () => {
        const logo = page.getByRole('img', { name: 'NVIDIA', exact: true })
        const theme = page.getByRole('combobox', { name: 'Theme' })
        await profileButton.click()
        await page.getByTestId('theme-selector-control').click()
        await theme.selectOption({ label: 'Light' })
        await page.keyboard.press('Escape')
        await page.keyboard.press('Escape')
        await expect(logo).toHaveCount(1)
        const lightSource = await logo.getAttribute('src')
        expect(lightSource).toBeTruthy()
        // The SVG artwork occupies two-thirds of its padded height: 57px gives a 38px logo.
        expect
            .soft(
                await logo.evaluate((image) => {
                    return image.getBoundingClientRect().height
                })
            )
            .toBeCloseTo(57, 1)
        await takeScreenshot(page, testInfo, 'collapsed-sidebar-light')

        await profileButton.click()
        await page.getByTestId('theme-selector-control').click()
        await theme.selectOption({ label: 'Dark' })
        await page.keyboard.press('Escape')
        await page.keyboard.press('Escape')
        await expect.soft(logo).toHaveCount(1)
        await expect.soft(logo).not.toHaveAttribute('src', lightSource!)
        expect
            .soft(
                await logo.evaluate((image) => {
                    return image.getBoundingClientRect().height
                })
            )
            .toBeCloseTo(57, 1)
        await takeScreenshot(page, testInfo, 'collapsed-sidebar-dark')
    })

    await page.reload()
    await expect.soft(sidebar).toHaveAttribute('data-collapsed', '')

    await resizeHandle.dblclick()
    await expect.soft(sidebar).not.toHaveAttribute('data-collapsed')
    await expect
        .soft(
            moduleSection(page, 'Break/Fix').getByRole('heading', {
                name: 'Break/Fix',
                exact: true,
            })
        )
        .toBeVisible()
    await takeScreenshot(page, testInfo, 'expanded-sidebar-handle')
})

test('sidebar width can be dragged, restored, and adjusted with the keyboard', async ({
    page,
}) => {
    await page.goto('/script')
    const sidebar = page.getByRole('complementary', { name: 'Side navigation' })
    const resizeHandle = page.getByTestId('side-nav-resize')

    await expect(sidebar).toHaveCSS('width', '256px')
    const bounds = await resizeHandle.boundingBox()
    expect(bounds).not.toBeNull()
    const x = bounds!.x + bounds!.width / 2
    const y = bounds!.y + bounds!.height / 2
    await page.mouse.move(x, y)
    await page.mouse.down()
    await page.mouse.move(x + 80, y, { steps: 8 })
    await page.mouse.up()
    await expect.soft(sidebar).toHaveCSS('width', '336px')

    await resizeHandle.dblclick()
    await expect.soft(sidebar).toHaveCSS('width', '64px')
    await resizeHandle.dblclick()
    await expect.soft(sidebar).toHaveCSS('width', '336px')
    await page.reload()
    await expect.soft(sidebar).toHaveCSS('width', '336px')

    const slider = page.getByRole('slider', { name: 'Sidebar width' })
    await slider.focus()
    await slider.press('ArrowRight')
    await expect.soft(sidebar).toHaveCSS('width', '352px')
    await slider.press('Home')
    await expect.soft(sidebar).toHaveCSS('width', '64px')
    await slider.press('End')
    await expect(sidebar).toHaveCSS('width', '480px')
    await page.setViewportSize({ width: 480, height: 900 })
    await expect.soft(sidebar).toHaveCSS('width', '320px')
    await page.setViewportSize({ width: 1440, height: 1080 })
    await expect.soft(sidebar).toHaveCSS('width', '480px')

    await resizeHandle.dblclick()
    await expect(sidebar).toHaveCSS('width', '64px')
    const collapsedBounds = await resizeHandle.boundingBox()
    expect(collapsedBounds).not.toBeNull()
    const collapsedX = collapsedBounds!.x + collapsedBounds!.width / 2
    await page.mouse.move(collapsedX, y)
    await page.mouse.down()
    await page.mouse.move(collapsedX + 200, y, { steps: 8 })
    await page.mouse.up()
    await expect.soft(sidebar).toHaveCSS('width', '264px')
    await page.reload()
    await expect(sidebar).toHaveCSS('width', '264px')

    await test.step('Drag shut and back open in the same gesture', async () => {
        const expandedBounds = await resizeHandle.boundingBox()
        expect(expandedBounds).not.toBeNull()
        const expandedX = expandedBounds!.x + expandedBounds!.width / 2
        await page.mouse.move(expandedX, y)
        await page.mouse.down()
        await page.mouse.move(expandedX - 160, y, { steps: 8 })
        await expect(sidebar).toHaveCSS('width', '64px')
        await page.mouse.move(expandedX + 16, y, { steps: 8 })
        await page.mouse.up()
        await expect(sidebar).toHaveCSS('width', '280px')
    })

    await test.step('Keep the dragged closed state and restore the expanded width', async () => {
        const expandedBounds = await resizeHandle.boundingBox()
        expect(expandedBounds).not.toBeNull()
        const expandedX = expandedBounds!.x + expandedBounds!.width / 2
        await page.mouse.move(expandedX, y)
        await page.mouse.down()
        await page.mouse.move(expandedX - 180, y, { steps: 8 })
        await page.mouse.up()
        await expect.soft(sidebar).toHaveCSS('width', '64px')
        await expect.soft(sidebar).toHaveAttribute('data-collapsed', '')
        await page.reload()
        await expect.soft(sidebar).toHaveCSS('width', '64px')
        await resizeHandle.dblclick()
        await expect.soft(sidebar).toHaveCSS('width', '280px')
        await resizeHandle.dblclick()
        await slider.focus()
        await slider.press('ArrowRight')
        await expect.soft(sidebar).toHaveCSS('width', '240px')
    })
})

test('pinned pages persist across browsers and tenants until unpinned', async ({
    page,
    browser,
    testData,
}, testInfo) => {
    await page.goto('/script')
    const breakfix = moduleSection(page, 'Break/Fix')
    const pinned = page.getByRole('region', { name: 'Pinned', exact: true })
    const pinnedHistory = pinned.getByRole('link', {
        name: 'History Events',
        exact: true,
    })

    await expect
        .soft(pinned.getByRole('heading', { name: 'Pinned', exact: true }))
        .toBeVisible()
    await expect.soft(pinnedHistory).toHaveCount(0)
    const history = breakfix.getByRole('link', {
        name: 'History Events',
        exact: true,
    })
    const pinHistory = breakfix.getByRole('button', {
        name: 'Pin History Events',
        exact: true,
    })
    await expect.soft(history).not.toBeInViewport()
    await breakfix
        .getByRole('heading', { name: 'Break/Fix', exact: true })
        .click()
    await expect.soft(pinHistory).toHaveCSS('opacity', '0')
    await history.hover()
    await expect.soft(pinHistory).toHaveCSS('opacity', '1')
    await pinHistory.hover()
    await expect
        .soft(pinHistory.locator('[internal-host][interaction-state]'))
        .toHaveCSS('background-image', 'none')
    await pinHistory.click()
    await expect
        .soft(pinnedHistory)
        .toHaveAttribute('href', '/history?tenant=default')

    await test.step('Pins follow the person into a fresh browser and another tenant', async () => {
        // A hard assertion waits for the save before another browser reads it.
        await expect(pinnedHistory).toBeVisible()
        const otherContext = await browser.newContext({
            baseURL: new URL(page.url()).origin,
        })
        try {
            const otherPage = await otherContext.newPage()
            await withUserEmail(otherPage, navigationUserEmail(testInfo))
            const tenantID = testData[NAVIGATION_TENANT_ID_KEY]
            expect(tenantID).toBeTruthy()
            await otherPage.goto(`/script?tenant=${tenantID}`)
            const otherPins = otherPage.getByRole('region', {
                name: 'Pinned',
                exact: true,
            })
            await expect
                .soft(
                    otherPins.getByRole('link', {
                        name: 'History Events',
                        exact: true,
                    })
                )
                .toHaveAttribute('href', `/history?tenant=${tenantID}`)
            await otherPage.goto(`/history?tenant=${tenantID}`)
            await expect
                .soft(
                    moduleSection(otherPage, 'Break/Fix').getByRole('link', {
                        name: 'History Events',
                        exact: true,
                    })
                )
                .not.toBeInViewport()
            await expect
                .soft(
                    otherPins.getByRole('link', {
                        name: 'History Events',
                        exact: true,
                    })
                )
                .toHaveAttribute('aria-current', 'page')
            await otherPage.goto('/script?tenant=default')
            await expect
                .soft(
                    otherPins.getByRole('link', {
                        name: 'History Events',
                        exact: true,
                    })
                )
                .toHaveAttribute('href', '/history?tenant=default')
        } finally {
            await otherContext.close()
        }
    })
    await page.reload()
    await expect
        .soft(pinnedHistory)
        .toHaveAttribute('href', '/history?tenant=default')
    await test.step('Pinned links remain available when their group is collapsed', async () => {
        await expect
            .soft(
                breakfix.getByRole('link', {
                    name: 'History Events',
                    exact: true,
                })
            )
            .not.toBeInViewport()
        await expect.soft(pinnedHistory).toBeVisible()
        const unpinHistory = pinned.getByRole('button', {
            name: 'Unpin History Events',
            exact: true,
        })
        await page
            .getByRole('heading', { name: 'Scripts', exact: true })
            .hover()
        await expect.soft(unpinHistory).toHaveCSS('opacity', '0')
        await pinnedHistory.hover()
        await expect.soft(unpinHistory).toHaveCSS('opacity', '1')
        await unpinHistory.hover()
        await expect
            .soft(unpinHistory.locator('[internal-host][interaction-state]'))
            .toHaveCSS('background-image', 'none')
        await unpinHistory.focus()
        await expect
            .soft(unpinHistory.locator('[internal-host][interaction-state]'))
            .toHaveCSS('background-image', 'none')
        await expect
            .soft(
                moduleSection(page, 'Automation').getByRole('link', {
                    name: 'Scripts',
                    exact: true,
                })
            )
            .toHaveAttribute('aria-current', 'page')
        await breakfix
            .getByRole('heading', { name: 'Break/Fix', exact: true })
            .click()
        await expect
            .soft(
                breakfix.getByRole('link', {
                    name: 'History Events',
                    exact: true,
                })
            )
            .toBeInViewport()
    })

    await test.step('Pinned navigation keeps the module closed while highlighting the page', async () => {
        await breakfix
            .getByRole('heading', { name: 'Break/Fix', exact: true })
            .click()
        for (let visit = 0; visit < 3; visit++) {
            await pinnedHistory.click()
            await expect(page).toHaveURL(/\/history\?tenant=default$/)
            await expect.soft(history).not.toBeInViewport()
        }
        await expect.soft(pinnedHistory).toHaveAttribute('aria-current', 'page')
        await expect.soft(history).not.toBeInViewport()
        await page.reload()
        await expect.soft(pinnedHistory).toHaveAttribute('aria-current', 'page')
        await expect.soft(history).not.toBeInViewport()

        await breakfix
            .getByRole('heading', { name: 'Break/Fix', exact: true })
            .click()
        await history.click()
        await expect(history).toBeInViewport()
        await page.reload()
        await expect.soft(history).toBeInViewport()
        await expect.soft(history).toHaveAttribute('aria-current', 'page')
    })

    await history.hover()
    await breakfix.getByRole('button', { name: 'Unpin History Events' }).click()
    await expect(pinnedHistory).toHaveCount(0)

    await page.goto('/script')
    await expect.soft(pinnedHistory).toHaveCount(0)
    await breakfix
        .getByRole('heading', { name: 'Break/Fix', exact: true })
        .click()
    await history.hover()
    await expect
        .soft(breakfix.getByRole('button', { name: 'Pin History Events' }))
        .toBeVisible()
})

test('sidebar links retain the tenant when opened without clicking', async ({
    page,
    context,
    testData,
}) => {
    const tenantID = testData[NAVIGATION_TENANT_ID_KEY] ?? ''
    expect(tenantID).toBeTruthy()
    await page.goto(`/monitor?tenant=${tenantID}`)

    const automation = moduleSection(page, 'Automation')
    await automation
        .getByRole('heading', { name: 'Automation', exact: true })
        .click()
    const scripts = automation.getByRole('link', {
        name: 'Scripts',
        exact: true,
    })
    await expect
        .soft(scripts)
        .toHaveAttribute('href', `/script?tenant=${tenantID}`)
    const runs = automation.getByRole('link', {
        name: 'Workflow Runs',
        exact: true,
    })
    await expect(runs).toHaveAttribute(
        'href',
        `/indexer/workflow_runs?tenant=${tenantID}`
    )

    const href = await runs.getAttribute('href')
    expect(href).toBeTruthy()
    const newTab = await context.newPage()
    await newTab.goto(new URL(href!, page.url()).toString())
    await expect.soft(newTab).toHaveURL(new URL(href!, page.url()).toString())
    await expect
        .soft(newTab.getByRole('button', { name: /^Switch tenant:/ }))
        .toContainText(tenantID)
    await newTab.close()
})

test('tenant switcher shows recent tenants and searches all tenants', async ({
    page,
    testData,
}, testInfo) => {
    const tenantID = testData[NAVIGATION_TENANT_ID_KEY] ?? ''
    const tenantDisplayName = testData[NAVIGATION_TENANT_DISPLAY_NAME_KEY] ?? ''
    expect(tenantID, `${NAVIGATION_TENANT_ID_KEY} must be seeded`).toBeTruthy()
    expect(
        tenantDisplayName,
        `${NAVIGATION_TENANT_DISPLAY_NAME_KEY} must be seeded`
    ).toBeTruthy()
    const tenantLabel = `${tenantID} - ${tenantDisplayName}`
    const defaultTenantLabel = 'default - Default Tenant'

    const tenantSwitcherButton = page.getByRole('button', {
        name: /^Switch tenant:/,
    })
    const tenantSwitcherDropdown = page.getByLabel('Tenant switcher', {
        exact: true,
    })
    const tenantSearch = tenantSwitcherDropdown.getByRole('searchbox', {
        name: 'Search all tenants',
    })
    const tenantList = tenantSwitcherDropdown.getByRole('menu', {
        name: 'Tenant options',
    })
    const visibleTenantItems = tenantList.getByRole('menuitem')
    const recentTenantItem = tenantList.getByRole('menuitem', {
        name: tenantLabel,
        includeHidden: true,
    })
    const defaultTenantItem = tenantList.getByRole('menuitem', {
        name: defaultTenantLabel,
        includeHidden: true,
    })
    const manageTenantsLink = tenantSwitcherDropdown.getByRole('link', {
        name: 'Manage tenants',
        exact: true,
    })
    const removeRecentTenantButton = tenantSwitcherDropdown.getByRole(
        'button',
        {
            name: `Remove ${tenantLabel} from recently visited`,
            exact: true,
        }
    )

    await test.step('Open the switcher with the current tenant in recents', async () => {
        await page.goto('/')
        await page.evaluate(function clearRecentTenantHistory(storageKey) {
            localStorage.removeItem(storageKey)
        }, RECENT_TENANT_UUIDS_STORAGE_KEY)
        await page.goto(`/monitor?tenant=${tenantID}`)
        await expectPageHeader(page)
        await expect(page).toHaveURL(
            new RegExp(`/monitor\\?tenant=${tenantID}$`)
        )
        await expect(tenantSwitcherButton).toBeVisible()

        await tenantSwitcherButton.click()
        await expect(tenantSwitcherDropdown).toHaveCSS('opacity', '1')
        await expect.soft(tenantSearch).toBeFocused()
        await expect
            .soft(tenantSearch)
            .toHaveAttribute('placeholder', 'Search all tenants...')
        await expect
            .soft(
                tenantSwitcherDropdown.getByText('Recently visited', {
                    exact: true,
                })
            )
            .toBeVisible()
        await expect
            .soft(recentTenantItem)
            .toHaveAttribute('aria-current', 'true')
        await expect
            .soft(defaultTenantItem)
            .not.toHaveAttribute('aria-current', 'true')
        await expect.soft(recentTenantItem).toBeVisible()
        await expect.soft(defaultTenantItem).toBeHidden()
        await expect.soft(visibleTenantItems).toHaveCount(1)
        await takeScreenshot(page, testInfo)
    })

    await test.step('Search all tenants and switch to another tenant', async () => {
        await tenantSearch.fill('Default Tenant')
        await expect(
            tenantSwitcherDropdown.getByText('Search results', { exact: true })
        ).toBeVisible()
        await expect(defaultTenantItem).toBeVisible()
        await defaultTenantItem.click()

        await expect(page).toHaveURL(/\/monitor\?tenant=default$/)
    })

    await test.step('Show recently visited tenants in visit order', async () => {
        await tenantSwitcherButton.click()
        await expect(tenantSwitcherDropdown).toHaveCSS('opacity', '1')
        await expect
            .soft(
                tenantSwitcherDropdown.getByText('Recently visited', {
                    exact: true,
                })
            )
            .toBeVisible()
        await expect.soft(defaultTenantItem).toBeVisible()
        await expect.soft(recentTenantItem).toBeVisible()
        await expect.soft(visibleTenantItems).toHaveCount(2)
        await expect
            .soft(visibleTenantItems.nth(0))
            .toContainText(defaultTenantLabel)
        await expect.soft(visibleTenantItems.nth(1)).toContainText(tenantLabel)
        await expect
            .soft(defaultTenantItem)
            .toHaveAttribute('aria-current', 'true')
        await expect
            .soft(recentTenantItem)
            .not.toHaveAttribute('aria-current', 'true')
    })

    await test.step('Remove a tenant from recently visited', async () => {
        await removeRecentTenantButton.click()
        await expect.soft(page).toHaveURL(/\/monitor\?tenant=default$/)
        await expect.soft(recentTenantItem).toBeHidden()
        await expect.soft(visibleTenantItems).toHaveCount(1)
    })

    await test.step('Search still finds a removed recent tenant', async () => {
        await tenantSearch.fill(tenantLabel)
        await expect.soft(recentTenantItem).toBeVisible()
        await expect.soft(removeRecentTenantButton).toBeHidden()
    })

    await test.step('Keep tenant management visible for an empty search', async () => {
        await tenantSearch.fill('tenant that does not exist')
        await expect
            .soft(
                tenantSwitcherDropdown.getByText('No tenants found', {
                    exact: true,
                })
            )
            .toBeVisible()
        await expect(manageTenantsLink).toBeVisible()
        await manageTenantsLink.click()

        await expect(page).toHaveURL(/\/tenants\?tenant=default$/)
    })
})

test('menu position switches between top and side and persists across navigation', async ({
    page,
    testData,
    browser,
}, testInfo) => {
    await page.setViewportSize({ width: 1920, height: 1080 })
    await page.goto('/script')
    const profileButton = page.getByRole('button', {
        name: 'Profile and settings',
    })
    const position = page.getByRole('combobox', { name: 'Menu position' })
    const topNav = page.getByRole('navigation', { name: 'Top modules' })
    const sidebar = page.getByRole('complementary', { name: 'Side navigation' })
    const resizeHandle = page.getByTestId('side-nav-resize')

    await test.step('Switch to top navigation from the collapsed sidebar', async () => {
        await moduleSection(page, 'Break/Fix')
            .getByRole('heading', { name: 'Break/Fix', exact: true })
            .click()
        await moduleSection(page, 'Break/Fix')
            .getByRole('link', { name: 'History Events', exact: true })
            .hover()
        await moduleSection(page, 'Break/Fix')
            .getByRole('button', { name: 'Pin History Events', exact: true })
            .click()
        await expect(
            page
                .getByRole('region', { name: 'Pinned', exact: true })
                .getByRole('link', { name: 'History Events', exact: true })
        ).toBeVisible()
        await resizeHandle.dblclick()
        await profileButton.click()
        await page.getByTestId('menu-position-control').click()
        await position.selectOption('top')
        await expect.soft(topNav).toBeVisible()
        await expect.soft(modulesNav(page)).toBeHidden()
        await expect.soft(resizeHandle).toBeHidden()
        await expect.soft(page).toHaveURL(/\/script\?tenant=default$/)
        const brand = topNav.getByRole('link', {
            name: 'Remediation Orchestrator',
            exact: true,
        })
        const automation = topNav.getByRole('button', {
            name: 'Automation',
            exact: true,
        })
        await expect
            .soft(brand.getByText('Remediation Orchestrator'))
            .toHaveCSS('white-space', 'normal')
        const brandBounds = await brand.boundingBox()
        const menuBounds = await automation.boundingBox()
        const profileBounds = await profileButton.boundingBox()
        expect(brandBounds).not.toBeNull()
        expect(menuBounds).not.toBeNull()
        expect(profileBounds).not.toBeNull()
        expect
            .soft(menuBounds!.y)
            .toBeLessThan(brandBounds!.y + brandBounds!.height)
        expect
            .soft(menuBounds!.y + menuBounds!.height)
            .toBeGreaterThan(brandBounds!.y)
        expect
            .soft(profileBounds!.y)
            .toBeLessThan(brandBounds!.y + brandBounds!.height)
        expect
            .soft(profileBounds!.y + profileBounds!.height)
            .toBeGreaterThan(brandBounds!.y)
        await page.setViewportSize({ width: 1440, height: 1080 })
        await expect.soft(brand).toBeInViewport({ ratio: 1 })
        await expect.soft(profileButton).toBeInViewport({ ratio: 1 })
    })

    await test.step('Keep the menu position dropdown anchored through repeated switches', async () => {
        const control = page.getByTestId('menu-position-control')
        const dropdown = control.locator('nve-dropdown')
        for (const nextPosition of [
            'Side',
            'Top',
            'Side',
            'Top',
            'Side',
            'Top',
        ]) {
            await profileButton.click()
            await control.click()
            await expect(dropdown).toHaveCSS('opacity', '1')
            const controlBounds = await control.boundingBox()
            const dropdownBounds = await dropdown.boundingBox()
            expect(controlBounds).not.toBeNull()
            expect(dropdownBounds).not.toBeNull()
            expect
                .soft(Math.abs(dropdownBounds!.x - controlBounds!.x))
                .toBeLessThan(4)
            const gapBelow = Math.abs(
                dropdownBounds!.y - controlBounds!.y - controlBounds!.height
            )
            const gapAbove = Math.abs(
                controlBounds!.y - dropdownBounds!.y - dropdownBounds!.height
            )
            expect.soft(Math.min(gapBelow, gapAbove)).toBeLessThan(12)
            await dropdown
                .getByRole('option', { name: nextPosition, exact: true })
                .click()
            await expect(position).toHaveValue(nextPosition.toLowerCase())
            await expect.soft(dropdown).toHaveCSS('opacity', '0')
        }
    })

    await test.step('Navigate from the top menu and keep the setting after a reload', async () => {
        await topNav
            .getByRole('button', { name: 'Automation', exact: true })
            .click()
        await topNav
            .getByRole('link', { name: 'Workflow Runs', exact: true })
            .click()
        await expect(page).toHaveURL(
            /\/indexer\/workflow_runs\?tenant=default$/
        )
        await page.reload()
        await expect.soft(topNav).toBeVisible()
        await profileButton.click()
        await expect.soft(position).toHaveValue('top')
        await expect
            .soft(page.getByRole('combobox', { name: 'Timezone' }))
            .toBeInViewport()
        await page.keyboard.press('Escape')
        await takeScreenshot(page, testInfo, 'top-menu')
    })

    await test.step('Menu position follows the account into a fresh browser', async () => {
        const otherContext = await browser.newContext({
            baseURL: new URL(page.url()).origin,
        })
        try {
            const otherPage = await otherContext.newPage()
            await withUserEmail(otherPage, navigationUserEmail(testInfo))
            await otherPage.goto('/script')
            await expect
                .soft(
                    otherPage.getByRole('navigation', { name: 'Top modules' })
                )
                .toBeVisible()
            await expect
                .soft(
                    otherPage.getByRole('complementary', {
                        name: 'Side navigation',
                    })
                )
                .toBeHidden()
            const newUserPage = await otherContext.newPage()
            await withUserEmail(
                newUserPage,
                `other-${navigationUserEmail(testInfo)}`
            )
            await newUserPage.goto('/script')
            await expect.soft(modulesNav(newUserPage)).toBeVisible()
            await expect
                .soft(
                    newUserPage.getByRole('navigation', { name: 'Top modules' })
                )
                .toBeHidden()
        } finally {
            await otherContext.close()
        }
    })

    await test.step('Keep top navigation when switching tenants', async () => {
        const tenantID = testData[NAVIGATION_TENANT_ID_KEY] ?? ''
        expect(tenantID).toBeTruthy()
        await page.getByRole('button', { name: /^Switch tenant:/ }).click()
        await page
            .getByRole('searchbox', { name: 'Search all tenants' })
            .fill(tenantID)
        await page.getByRole('menuitem', { name: new RegExp(tenantID) }).click()
        await expect(page).toHaveURL(
            new RegExp(`/indexer/workflow_runs\\?tenant=${tenantID}$`)
        )
        await expect.soft(topNav).toBeVisible()
        await page.getByRole('button', { name: /^Switch tenant:/ }).click()
        await page
            .getByRole('searchbox', { name: 'Search all tenants' })
            .fill('Default Tenant')
        await page
            .getByRole('menuitem', {
                name: 'default - Default Tenant',
            })
            .click()
        await expect(page).toHaveURL(
            /\/indexer\/workflow_runs\?tenant=default$/
        )
    })

    await test.step('Restore sidebar state and pins', async () => {
        await expect(topNav).toBeVisible()
        await profileButton.click()
        await page.getByTestId('menu-position-control').click()
        await position.selectOption('side')
        await expect.soft(topNav).toBeHidden()
        await expect.soft(sidebar).toHaveAttribute('data-collapsed', '')
        await resizeHandle.dblclick()
        await expect
            .soft(
                page
                    .getByRole('region', { name: 'Pinned', exact: true })
                    .getByRole('link', { name: 'History Events', exact: true })
            )
            .toBeVisible()
        await page.reload()
        await expect.soft(modulesNav(page)).toBeVisible()
        await expect.soft(topNav).toBeHidden()
    })
})

test('selected sidebar page stays visible through navigation and reload', async ({
    page,
}, testInfo) => {
    await page.addInitScript(function observeSidebarStartup() {
        document.addEventListener(
            'maestro:ready',
            function recordStartupTransitions() {
                requestAnimationFrame(function inspectGroupTransitions() {
                    const transitions = Array.from(
                        document.querySelectorAll(
                            '#maestro-side-nav nve-accordion'
                        )
                    )
                        .flatMap((group) => {
                            return group.shadowRoot!.getAnimations()
                        })
                        .filter((animation) => {
                            return (
                                animation instanceof CSSTransition &&
                                animation.transitionProperty === 'height'
                            )
                        })
                    document.documentElement.dataset.sidebarStartupTransitions =
                        String(transitions.length)
                })
            },
            { once: true }
        )
    })
    await page.goto('/script')
    await expect
        .soft(page.locator(':root'))
        .toHaveAttribute('data-sidebar-startup-transitions', '0')
    const automation = moduleSection(page, 'Automation')
    const scripts = automation.getByRole('link', {
        name: 'Scripts',
        exact: true,
    })
    await expect.soft(scripts).toBeVisible()
    await expect.soft(scripts).toHaveAttribute('aria-current', 'page')

    const history = automation.getByRole('link', {
        name: 'Workflow Runs',
        exact: true,
    })
    await history.click()
    await expect(page).toHaveURL(/\/indexer\/workflow_runs\?tenant=default$/)
    await expect.soft(history).toBeVisible()
    await expect.soft(history).toHaveAttribute('aria-current', 'page')
    const selectedRow = automation.locator('nve-button[selected]')
    await expect(selectedRow).toHaveCount(1)
    await expect
        .soft(selectedRow.locator('[internal-host][interaction-state]'))
        .not.toHaveCSS('background-color', 'rgba(0, 0, 0, 0)')
    await page.reload()
    await expect
        .soft(page.locator(':root'))
        .toHaveAttribute('data-sidebar-startup-transitions', '0')
    await expect.soft(history).toBeVisible()
    await expect.soft(history).toHaveAttribute('aria-current', 'page')
    await takeScreenshot(page, testInfo, 'selected-sidebar-page')

    await automation.getByRole('link', { name: 'Scripts', exact: true }).click()
    await expect(page).toHaveURL(/\/script\?tenant=default$/)
    await expect.soft(scripts).toBeVisible()
    await expect.soft(scripts).toHaveAttribute('aria-current', 'page')
    await expect.soft(history).not.toHaveAttribute('aria-current', 'page')
})

test('top navigation keeps every page available through responsive More overflow', async ({
    page,
}, testInfo) => {
    await page.setViewportSize({ width: 2560, height: 1080 })
    await page.goto('/script')
    const availablePages = await modulesNav(page)
        .getByRole('link', { includeHidden: true })
        .evaluateAll(function readPaths(links) {
            return links
                .map(function readPath(link) {
                    return link.getAttribute('href')!
                })
                .sort()
        })
    expect(availablePages.length).toBeGreaterThan(0)
    const profile = page.getByRole('button', { name: 'Profile and settings' })
    const position = page.getByRole('combobox', { name: 'Menu position' })
    await profile.click()
    await page.getByTestId('menu-position-control').click()
    await position.selectOption('top')
    const topNav = page.getByRole('navigation', { name: 'Top modules' })
    const more = topNav.getByRole('button', { name: 'More', exact: true })
    const overflow = topNav.locator('#top-nav-more-dropdown')
    await expect.soft(more).toBeHidden()

    await page.setViewportSize({ width: 768, height: 1024 })
    await expect(more).toBeInViewport({ ratio: 1 })
    await expect.soft(profile).toBeInViewport({ ratio: 1 })
    await expect
        .soft(page.getByRole('button', { name: /^Switch tenant:/ }))
        .toBeInViewport({ ratio: 1 })
    await more.focus()
    await more.press('Enter')
    await expect(overflow).toHaveCSS('opacity', '1')
    for (const group of await overflow.locator('nve-menu-group').all()) {
        if (await group.isVisible()) await group.getByRole('button').click()
    }
    const reachablePages = await overflow
        .getByRole('link')
        .evaluateAll(function readPaths(links) {
            return links.map(function readPath(link) {
                return link.getAttribute('href')!
            })
        })
    await page.keyboard.press('Escape')
    await expect.soft(overflow).toHaveCSS('opacity', '0')
    await expect.soft(more).toBeFocused()
    for (const entry of await topNav
        .locator('[data-top-nav-entry]:not([hidden])')
        .all()) {
        const trigger = entry.locator('[popovertarget]')
        if (await trigger.count()) await trigger.click()
        reachablePages.push(
            ...(await entry
                .getByRole('link')
                .evaluateAll(function readPaths(links) {
                    return links.map(function readPath(link) {
                        return link.getAttribute('href')!
                    })
                }))
        )
        await page.keyboard.press('Escape')
    }
    expect.soft(reachablePages.sort()).toEqual(availablePages)

    await more.click()
    await overflow
        .getByRole('link', { name: 'Workflow Runs', exact: true })
        .click()
    await expect(page).toHaveURL(/\/indexer\/workflow_runs\?tenant=default$/)
    await more.click()
    await overflow
        .getByRole('button', { name: 'Automation', exact: true })
        .click()
    await expect
        .soft(
            overflow.getByRole('link', { name: 'Workflow Runs', exact: true })
        )
        .toHaveAttribute('aria-current', 'page')
    await takeScreenshot(page, testInfo, 'top-nav-more')

    await page.setViewportSize({ width: 2560, height: 1080 })
    await expect.soft(more).toBeHidden()
    await expect.soft(overflow).toHaveCSS('opacity', '0')
    await expect
        .soft(topNav.getByRole('button', { name: 'Automation', exact: true }))
        .toBeInViewport({ ratio: 1 })
    await page.setViewportSize({ width: 1024, height: 768 })
    await expect(more).toBeInViewport({ ratio: 1 })
    await more.click()
    await expect.soft(overflow).toHaveCSS('opacity', '1')
    await expect.soft(profile).toBeInViewport({ ratio: 1 })
    await page.keyboard.press('Escape')
    await profile.click()
    await page.getByTestId('menu-position-control').click()
    await position.selectOption('side')
    await expect(
        page.getByRole('complementary', { name: 'Side navigation' })
    ).toBeVisible()
    await expect(topNav).toBeHidden()
    await profile.click()
    await page.getByTestId('menu-position-control').click()
    await position.selectOption('top')
    await expect(more).toBeInViewport({ ratio: 1 })
    await more.click()
    await expect.soft(overflow).toHaveCSS('opacity', '1')
})

test('failed menu position saves retain the current layout and allow retry', async ({
    page,
}) => {
    await page.goto('/script')
    const profileButton = page.getByRole('button', {
        name: 'Profile and settings',
    })
    const position = page.getByRole('combobox', { name: 'Menu position' })
    await page.route(
        '**/api/v1/preferences/navigation/layout*',
        async function failSave(route) {
            await route.fulfill({ status: 500, body: 'Save failed' })
        }
    )
    await profileButton.click()
    await page.getByTestId('menu-position-control').click()
    await withExpectedConsoleErrors(
        page,
        async function rejectMenuPositionSave() {
            await position.selectOption('top')
            await expect(
                page.getByText('Could not save menu position', { exact: true })
            ).toBeVisible()
        },
        {
            expectedErrors: [
                /Failed to load resource: the server responded with a status of 500/,
            ],
        }
    )
    await expect.soft(modulesNav(page)).toBeVisible()
    await profileButton.click()
    await expect.soft(position).toHaveValue('side')
    await expect.soft(position).toBeEnabled()
    await page.unroute('**/api/v1/preferences/navigation/layout*')
    await page.getByTestId('menu-position-control').click()
    await position.selectOption('top')
    await expect(
        page.getByRole('navigation', { name: 'Top modules' })
    ).toBeVisible()
    await page.reload()
    await expect
        .soft(page.getByRole('navigation', { name: 'Top modules' }))
        .toBeVisible()
})

test('duplicate pinned labels include their parent and simplify after unpinning', async ({
    page,
}) => {
    await page.goto('/script')
    const pinned = page.getByRole('region', { name: 'Pinned', exact: true })
    for (const label of ['Slurm', 'Kubernetes']) {
        const section = moduleSection(page, label)
        await section.getByRole('heading', { name: label, exact: true }).click()
        await section
            .getByRole('button', { name: 'Pin Nodes', exact: true })
            .click()
        await expect(pinned.getByRole('link')).toHaveCount(
            label === 'Slurm' ? 1 : 2
        )
    }
    await expect
        .soft(pinned.getByRole('link', { name: 'Slurm / Nodes', exact: true }))
        .toHaveAttribute('href', '/slurm/nodes?tenant=default')
    await expect
        .soft(
            pinned.getByRole('link', {
                name: 'Kubernetes / Nodes',
                exact: true,
            })
        )
        .toHaveAttribute('href', '/kubernetes/nodes?tenant=default')
    await page.reload()
    const unpinSlurm = pinned.getByRole('button', {
        name: 'Unpin Slurm / Nodes',
        exact: true,
    })
    await unpinSlurm.focus()
    await unpinSlurm.press('Enter')
    await expect
        .soft(pinned.getByRole('link', { name: 'Nodes', exact: true }))
        .toHaveAttribute('href', '/kubernetes/nodes?tenant=default')
    await expect
        .soft(
            pinned.getByRole('link', {
                name: 'Kubernetes / Nodes',
                exact: true,
            })
        )
        .toHaveCount(0)
})

test('unpinning with the keyboard restores focus to the next pin and then settings', async ({
    page,
}) => {
    await page.goto('/script')
    const automation = moduleSection(page, 'Automation')
    const pinned = page.getByRole('region', { name: 'Pinned', exact: true })
    for (const name of ['Scripts', 'Workflow Runs']) {
        await automation
            .getByRole('button', { name: `Pin ${name}`, exact: true })
            .click()
        await expect(
            pinned.getByRole('button', { name: `Unpin ${name}`, exact: true })
        ).toBeEnabled()
    }
    const first = pinned.getByRole('button', {
        name: 'Unpin Scripts',
        exact: true,
    })
    await first.focus()
    await first.press('Enter')
    const remaining = pinned.getByRole('button', {
        name: 'Unpin Workflow Runs',
        exact: true,
    })
    await expect(remaining).toBeFocused()
    await remaining.press('Enter')
    await expect
        .soft(
            page.getByRole('button', {
                name: 'Profile and settings',
                exact: true,
            })
        )
        .toBeFocused()
    await expect.soft(pinned.getByRole('link')).toHaveCount(0)
})

test('failed pin retries render the refreshed server snapshot without the unsaved action', async ({
    page,
}) => {
    await page.goto('/script')
    let writes = 0
    await page.route(
        '**/api/v1/preferences/navigation/pinned-pages*',
        async function conflictThenFail(route) {
            if (route.request().method() === 'GET') {
                await route.fulfill({
                    status: 200,
                    contentType: 'application/json',
                    headers: { 'X-Preference-Revision': '7' },
                    body: JSON.stringify({
                        formatVersion: 1,
                        pins: ['/script'],
                    }),
                })
            } else {
                writes++
                await route.fulfill({
                    status: writes === 1 ? 409 : 500,
                    body: 'Save failed',
                })
            }
        }
    )
    await withExpectedConsoleErrors(
        page,
        async function pinWithConflict() {
            await moduleSection(page, 'Automation')
                .getByRole('button', { name: 'Pin Workflow Runs', exact: true })
                .click()
            await expect(
                page.getByText('Could not save pinned pages', { exact: true })
            ).toBeVisible()
        },
        {
            expectedErrors: [
                /Failed to load resource: the server responded with a status of 409/,
                /Failed to load resource: the server responded with a status of 500/,
            ],
        }
    )
    const pinned = page.getByRole('region', { name: 'Pinned', exact: true })
    await expect
        .soft(pinned.getByRole('link', { name: 'Scripts', exact: true }))
        .toBeVisible()
    await expect
        .soft(pinned.getByRole('link', { name: 'Workflow Runs', exact: true }))
        .toHaveCount(0)
    await expect
        .soft(
            moduleSection(page, 'Automation').getByRole('button', {
                name: 'Pin Workflow Runs',
                exact: true,
            })
        )
        .toBeEnabled()
})

test('unavailable pins can be removed to make room without becoming navigation links', async ({
    page,
}) => {
    const paths = Array.from(
        { length: 128 },
        function unavailablePath(_, index) {
            return `/unavailable/${index}`
        }
    )
    const matchScript = function matchScript(url: URL) {
        return url.pathname === '/script'
    }
    await page.route(matchScript, async function savedUnavailablePins(route) {
        const response = await route.fetch()
        const body = await response.text()
        const snapshot = JSON.stringify({
            formatVersion: 1,
            pins: paths,
        }).replaceAll('"', '&quot;')
        await route.fulfill({
            response,
            body: body.replace(
                /data-preference-pins="[^"]*"/,
                `data-preference-pins="${snapshot}"`
            ),
        })
    })
    await page.goto('/script')
    await page.unroute(matchScript)
    const pinned = page.getByRole('region', { name: 'Pinned', exact: true })
    await pinned
        .getByRole('heading', { name: 'Unavailable pages (128)', exact: true })
        .click()
    await expect.soft(pinned.getByRole('link')).toHaveCount(0)
    await pinned
        .getByRole('button', {
            name: 'Remove unavailable pin /unavailable/0',
            exact: true,
        })
        .click()
    await expect(
        pinned.getByRole('heading', {
            name: 'Unavailable pages (127)',
            exact: true,
        })
    ).toBeVisible()
    await moduleSection(page, 'Automation')
        .getByRole('button', { name: 'Pin Scripts', exact: true })
        .click()
    await expect(
        pinned.getByRole('link', { name: 'Scripts', exact: true })
    ).toBeVisible()
    await page.reload()
    await expect
        .soft(
            pinned.getByRole('heading', {
                name: 'Unavailable pages (127)',
                exact: true,
            })
        )
        .toBeVisible()
    await expect.soft(pinned.getByRole('link')).toHaveCount(1)
})

test('tenant search stays open when top navigation overflows', async ({
    page,
}) => {
    await page.setViewportSize({ width: 2560, height: 1080 })
    await page.goto('/script')
    await page
        .getByRole('button', { name: 'Profile and settings', exact: true })
        .click()
    await page.getByTestId('menu-position-control').click()
    await page
        .getByRole('combobox', { name: 'Menu position', exact: true })
        .selectOption('top')
    const topNav = page.getByRole('navigation', {
        name: 'Top modules',
        exact: true,
    })
    await expect(topNav).toBeVisible()
    await topNav.getByRole('button', { name: /^Switch tenant:/ }).click()
    const search = page.getByRole('searchbox', {
        name: 'Search all tenants',
        exact: true,
    })
    await search.fill('default')
    await page.setViewportSize({ width: 768, height: 1024 })
    await expect
        .soft(page.getByLabel('Tenant switcher', { exact: true }))
        .toHaveCSS('opacity', '1')
    await expect.soft(search).toHaveValue('default')
    await expect.soft(search).toBeFocused()
})

test('More stays reachable without overlapping other controls on a narrow viewport', async ({
    page,
}, testInfo) => {
    await page.goto('/script')
    await page
        .getByRole('button', { name: 'Profile and settings', exact: true })
        .click()
    await page.getByTestId('menu-position-control').click()
    await page
        .getByRole('combobox', { name: 'Menu position', exact: true })
        .selectOption('top')
    const topNav = page.getByRole('navigation', {
        name: 'Top modules',
        exact: true,
    })
    await expect(topNav).toBeVisible()
    await page.setViewportSize({ width: 320, height: 720 })
    const more = topNav.getByRole('button', { name: 'More', exact: true })
    await expect(more).toBeInViewport({ ratio: 1 })
    const moreBounds = await more.boundingBox()
    expect(moreBounds).not.toBeNull()
    for (const control of [
        topNav.getByRole('button', {
            name: 'Profile and settings',
            exact: true,
        }),
        topNav.getByRole('button', { name: /^Switch tenant:/ }),
    ]) {
        const bounds = await control.boundingBox()
        expect(bounds).not.toBeNull()
        const overlaps =
            moreBounds!.x < bounds!.x + bounds!.width &&
            moreBounds!.x + moreBounds!.width > bounds!.x &&
            moreBounds!.y < bounds!.y + bounds!.height &&
            moreBounds!.y + moreBounds!.height > bounds!.y
        expect.soft(overlaps).toBe(false)
    }
    await more.click()
    const dropdown = topNav.locator('#top-nav-more-dropdown')
    await dropdown
        .getByRole('button', { name: 'Automation', exact: true })
        .click()
    await expect
        .soft(
            dropdown.getByRole('link', { name: 'Workflow Runs', exact: true })
        )
        .toBeVisible()
    await expect.soft(dropdown).toHaveCSS('opacity', '1')
    await takeScreenshot(page, testInfo, 'top-nav-narrow-more')
})

test('touch navigation keeps pin controls visible without hovering', async ({
    page,
    browser,
}, testInfo) => {
    await page.goto('/script')
    const context = await browser.newContext({
        baseURL: new URL(page.url()).origin,
        hasTouch: true,
        isMobile: true,
        viewport: { width: 390, height: 844 },
    })
    try {
        const touch = await context.newPage()
        await withUserEmail(touch, `${navigationUserEmail(testInfo)}-touch`)
        await touch.goto('/script')
        const pin = moduleSection(touch, 'Automation').getByRole('button', {
            name: 'Pin Scripts',
            exact: true,
        })
        await expect.soft(pin).toHaveCSS('opacity', '1')
        await pin.tap()
        const unpin = touch
            .getByRole('region', { name: 'Pinned', exact: true })
            .getByRole('button', { name: 'Unpin Scripts', exact: true })
        await expect.soft(unpin).toHaveCSS('opacity', '1')
        await takeScreenshot(touch, testInfo, 'touch-pins')
    } finally {
        await context.close()
    }
})
