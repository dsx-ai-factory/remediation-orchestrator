// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// A copied branch has the same commit as the original PR. Verify that mapping
// before updating a comment, and use analyses for this exact commit rather
// than the potentially older open-alert state of the branch.
module.exports = async function report({ github, context, core, result }) {
    const match = /^refs\/heads\/pull-request\/([1-9][0-9]*)$/.exec(context.ref)
    if (!match) throw new Error('Expected a copy-pr-bot branch')
    const repo = context.repo
    const issue_number = Number(match[1])
    const marker = '<!-- remediation-orchestrator-codeql-report -->'
    const currentPR = async () => {
        const { data: pr } = await github.rest.pulls.get({
            ...repo,
            pull_number: issue_number,
        })
        return pr.state === 'open' && pr.head.sha === context.sha
    }
    if (!(await currentPR())) {
        core.info(
            'PR is closed or has moved beyond the scanned commit; skipping report.'
        )
        return
    }

    const base = `${context.serverUrl}/${repo.owner}/${repo.repo}`
    const run = `${base}/actions/runs/${context.runId}`
    const lines = [
        marker,
        '',
        '### CodeQL',
        '',
        `Scanned commit: [\`${context.sha}\`](${base}/commit/${context.sha})`,
        '',
    ]
    let failure
    if (result !== 'success') {
        lines.push(
            `Analysis finished with status **${result}**. Findings are incomplete; review the [workflow run](${run}).`
        )
    } else {
        try {
            const analyses = await github.paginate(
                github.rest.codeScanning.listRecentAnalyses,
                {
                    ...repo,
                    ref: context.ref,
                    tool_name: 'CodeQL',
                    per_page: 100,
                }
            )
            const warnings = []
            lines.push('| Language | Reported results |', '| --- | --- |')
            for (const [language, category] of [
                ['Go', '/language:go'],
                [
                    'JavaScript / TypeScript / TSX',
                    '/language:javascript-typescript',
                ],
            ]) {
                const analysis = analyses.find(
                    (a) =>
                        a.commit_sha === context.sha && a.category === category
                )
                if (
                    !analysis ||
                    analysis.error ||
                    !Number.isInteger(analysis.results_count) ||
                    analysis.results_count < 0
                ) {
                    throw new Error(
                        `No successful ${language} analysis for the scanned commit`
                    )
                }
                lines.push(`| ${language} | ${analysis.results_count} |`)
                if (analysis.warning)
                    warnings.push(
                        `${language} extraction has warnings; review the workflow logs.`
                    )
            }
            const query = encodeURIComponent(
                `is:open tool:CodeQL ref:${context.ref}`
            )
            lines.push(
                '',
                `[Review code scanning for this branch](${base}/security/code-scanning?query=${query}).`,
                '',
                'Results can include existing findings; this is not a count of issues introduced by the PR. Findings do not fail the analysis job.'
            )
            for (const warning of warnings) lines.push('', warning)
        } catch (error) {
            failure = error
            lines.splice(6)
            lines.push(
                `Analysis completed, but results for this commit could not be verified. Review the [workflow run](${run}) and code scanning.`
            )
        }
    }
    lines.push(
        '',
        `[Workflow run](${run}) · [Coverage and triage policy](${base}/blob/${context.sha}/.github/CODE_SCANNING.md)`
    )
    const comments = await github.paginate(github.rest.issues.listComments, {
        ...repo,
        issue_number,
        per_page: 100,
    })
    // Recheck after API reads so a slow scan cannot overwrite a newer PR report.
    if (!(await currentPR())) return
    const existing = comments.find(
        (c) =>
            c.user?.login === 'github-actions[bot]' &&
            c.body?.startsWith(marker)
    )
    const body = lines.join('\n')
    if (existing) {
        await github.rest.issues.updateComment({
            ...repo,
            comment_id: existing.id,
            body,
        })
    } else {
        await github.rest.issues.createComment({ ...repo, issue_number, body })
    }
    if (failure)
        core.setFailed(
            `CodeQL results could not be verified: ${failure.message}`
        )
}
