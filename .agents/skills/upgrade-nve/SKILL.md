---
name: upgrade-nve
description: "Use to upgrade NVIDIA Elements packages and produce a codebase-specific impact report for Remediation Orchestrator."
---

<!-- Generated file: .agents/skills/upgrade-nve/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->

<!-- Source: .rules-source/skills/upgrade-nve/SKILL.md -->
# Upgrade NVIDIA Elements

Upgrade NV Elements packages and report how the upgrade affects this repository.

## Workflow

1. Read the root `package.json` and record current versions of:

   - `@nve/elements`
   - `@nve/styles`
   - `@nve/themes`
   - `@nve-labs/code`

2. Use the configured Elements MCP server to fetch fresh changelogs for each package. Fetch enough entries to cover every version between the current version and the latest version; start with a limit of 50.

3. Update `package.json` to the latest `^<version>` for those packages. Do not update `@nve-labs/lint`.

4. Regenerate dependencies from the repository root:

   ```bash
   bazel run -- @pnpm --dir "$PWD" install --no-frozen-lockfile
   ```

5. Search HTML and TypeScript usage of:

   - `nve-*` components
   - NVE attributes such as `container`, `stripe`, `behavior-select`, `modal`, and `closable`
   - `grid-column` style overrides on `nve-grid-cell`

6. Cross-reference changelogs with actual usage. Only flag changes inside the upgrade range and only when the repo uses the affected component or pattern.

7. For affected components, fetch current API docs from the Elements MCP server and compare used attributes/properties against changed or removed API surface.

8. Present the report and write it to `upgrade-nve-report.md` with priority sections:

   - **HIGH**: active repo usage where behavior, layout, styling, or bugs changed
   - **MEDIUM**: relevant component changes that are unlikely to visibly break behavior
   - **LOW**: changes to packages or components not used here, included for awareness

For each HIGH item, include the changelog entry, affected files, Remediation Orchestrator page URL for manual verification, and what specifically to verify.

## URL Mapping

For each affected template, find the route registration in Go code and include the Remediation Orchestrator URL that loads the template.

For example, a change that affects `modules/monitor/templates/overview.html` points to the `/monitor` page, because that URL loads the template.

## Rules

- Fetch fresh changelogs; do not rely on remembered version numbers.
- Keep the report actionable and concise.
- Group related changelog entries instead of listing every patch separately.
