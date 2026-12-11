// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { test, expect, takeScreenshot } from '@/utils/fixtures'
import { expectPageHeader } from '@/utils/assertions'
import type { Page, Route } from '@playwright/test'

const STATUS_ROUTE = '**/api/v1/workflows/maintenance_status'

function mockMaintenanceStatus(
    page: Page,
    response: {
        status: string
        maintenance_mode: boolean
        workflows: unknown[]
    }
) {
    return page.route(STATUS_ROUTE, async function (route: Route) {
        await route.fulfill({ json: response })
    })
}

const runningResponse = {
    status: 'running',
    maintenance_mode: false,
    workflows: [],
}

test.describe('maintenance banner', () => {
    test('no banner when status is running and maintenance_mode is off', async ({
        page,
    }) => {
        await mockMaintenanceStatus(page, runningResponse)
        await page.goto('/workflows')
        await expectPageHeader(page)

        await expect(
            page.getByTestId('maintenance-banner').locator('nve-alert')
        ).toHaveCount(0)
    })

    test('banner shows all-paused message when status is paused and maintenance_mode is off', async ({
        page,
    }, testInfo) => {
        await mockMaintenanceStatus(page, {
            status: 'paused',
            maintenance_mode: false,
            workflows: [
                {
                    script_name: 'breakfix',
                    workflow_name: 'triage',
                    status: 'disabled',
                },
            ],
        })
        await page.goto('/workflows')
        await expectPageHeader(page)

        const alert = page
            .getByTestId('maintenance-banner')
            .locator('nve-alert')
        await expect(alert).toHaveCount(1)
        await expect.soft(alert).toHaveAttribute('title', 'Workflows Paused')
        await expect
            .soft(alert)
            .toContainText(
                'All pause-on-maintenance workflows are paused and will not launch. Resume them from Break/Fix > Maintenance.'
            )
        await takeScreenshot(page, testInfo)
    })

    test('banner shows partial message when status is partially_running', async ({
        page,
    }) => {
        await mockMaintenanceStatus(page, {
            status: 'partially_running',
            maintenance_mode: false,
            workflows: [
                {
                    script_name: 'breakfix',
                    workflow_name: 'triage',
                    status: 'disabled',
                },
                {
                    script_name: 'breakfix',
                    workflow_name: 'screen',
                    status: 'running',
                },
            ],
        })
        await page.goto('/workflows')
        await expectPageHeader(page)

        const alert = page
            .getByTestId('maintenance-banner')
            .locator('nve-alert')
        await expect(alert).toHaveCount(1)
        await expect
            .soft(alert)
            .toHaveAttribute('title', 'Workflows Partially Paused')
        await expect
            .soft(alert)
            .toContainText(
                'Some pause-on-maintenance workflows are paused and will not launch. Resume them from Break/Fix > Maintenance.'
            )
    })

    test('banner shows maintenance mode message when maintenance_mode is true and no workflows paused', async ({
        page,
    }) => {
        await mockMaintenanceStatus(page, {
            status: 'paused',
            maintenance_mode: true,
            workflows: [],
        })
        await page.goto('/workflows')
        await expectPageHeader(page)

        const alert = page
            .getByTestId('maintenance-banner')
            .locator('nve-alert')
        await expect(alert).toHaveCount(1)
        await expect
            .soft(alert)
            .toHaveAttribute('title', 'Maintenance Mode Is Enabled')
        await expect
            .soft(alert)
            .toContainText(
                'SSH commands on breakfix nodes are blocked. Resume from Break/Fix > Maintenance to end it.'
            )
    })

    test('banner shows combined message when maintenance_mode is true and workflows are paused', async ({
        page,
    }) => {
        await mockMaintenanceStatus(page, {
            status: 'paused',
            maintenance_mode: true,
            workflows: [
                {
                    script_name: 'breakfix',
                    workflow_name: 'triage',
                    status: 'disabled',
                },
            ],
        })
        await page.goto('/workflows')
        await expectPageHeader(page)

        const alert = page
            .getByTestId('maintenance-banner')
            .locator('nve-alert')
        await expect(alert).toHaveCount(1)
        await expect
            .soft(alert)
            .toHaveAttribute('title', 'Maintenance Mode Is Enabled')
        await expect
            .soft(alert)
            .toContainText(
                'SSH is blocked and all pause-on-maintenance workflows are paused. Resume them from Break/Fix > Maintenance.'
            )
    })

    const row = (workflow_name: string, status: string) => ({
        script_name: 'breakfix',
        workflow_name,
        status,
    })
    const plainHint =
        ' Workflows an operator disabled outside the pause can be enabled from Workflow Management.'
    for (const tc of [
        {
            name: 'held and plain operator disables',
            response: {
                status: 'paused',
                maintenance_mode: false,
                workflows: [
                    row('triage', 'disabled'),
                    row('screen', 'manually_disabled'),
                ],
            },
            title: 'Workflows Partially Paused',
            text:
                'Some pause-on-maintenance workflows are paused and will not launch. Resume them from Break/Fix > Maintenance.' +
                plainHint,
        },
        {
            name: 'fenced and plain operator disables',
            response: {
                status: 'paused',
                maintenance_mode: false,
                workflows: [
                    row('triage', 'fenced_manually_disabled'),
                    row('screen', 'manually_disabled'),
                ],
            },
            title: 'Workflows Partially Paused',
            text:
                'Some pause-on-maintenance workflows are paused and will not launch. End the pause from Break/Fix > Maintenance. Workflows an operator disabled stay disabled after resume.' +
                plainHint,
        },
        {
            name: 'maintenance mode with held and fenced workflows',
            response: {
                status: 'paused',
                maintenance_mode: true,
                workflows: [
                    row('triage', 'disabled'),
                    row('screen', 'fenced_manually_disabled'),
                ],
            },
            title: 'Maintenance Mode Is Enabled',
            text: 'SSH is blocked and all pause-on-maintenance workflows are paused. End the pause from Break/Fix > Maintenance. Workflows an operator disabled stay disabled after resume.',
        },
        {
            name: 'maintenance mode with only a plain operator disable',
            response: {
                status: 'paused',
                maintenance_mode: true,
                workflows: [row('triage', 'manually_disabled')],
            },
            title: 'Maintenance Mode Is Enabled',
            text:
                'SSH commands on breakfix nodes are blocked. Resume from Break/Fix > Maintenance to end it.' +
                plainHint,
        },
    ]) {
        test(`banner wording for ${tc.name}`, async ({ page }) => {
            await mockMaintenanceStatus(page, tc.response)
            await page.goto('/workflows')
            await expectPageHeader(page)

            const alert = page
                .getByTestId('maintenance-banner')
                .locator('nve-alert')
            await expect(alert).toHaveCount(1)
            await expect.soft(alert).toHaveAttribute('title', tc.title)
            await expect.soft(alert).toContainText(tc.text)
            if (!tc.text.includes(plainHint)) {
                await expect.soft(alert).not.toContainText(plainHint)
            }
        })
    }
})
