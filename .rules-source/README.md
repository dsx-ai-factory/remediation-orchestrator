# Rules Source Files

This directory contains the single source of truth for development rules that are shared between Cursor IDE, Claude Code, and Codex.

## Editing Rules

1. **Edit files in `.rules-source/` directory only**
2. **Run `bazel run //.rules-source:generate-rules` to regenerate tool-specific versions and remove stale generated outputs**
3. **Use `bazel run //.rules-source:generate-rules -- --check` to validate sync without rewriting files**
4. **Commit both source and generated files**

## Frontmatter Format

Use the unified `patterns` key for file matching:

```yaml
---
description: Brief description of the rule
patterns:
  - pattern/to/match/**/*.ext
  - another/pattern/**/*.*
codex_skill: true
alwaysApply: false  # Optional, defaults to false
---
```

`codex_skill` is optional. When true, the generator creates `.agents/skills/<rule-name>/SKILL.md` for Codex progressive disclosure. Cursor and Claude renderers exclude this key.

## Tool Placeholders

Use placeholders for tool-specific content:

- `{{TOOL}}` - Tool name ("Cursor", "claude", or "Codex")
- `{{TOOL_DIR}}` - Tool-specific output location marker (".cursor", ".claude", or ".agents/skills")
- `{{TOOL_EXT}}` - File extension (".mdc", ".md", or empty for Codex outputs)

Prefer tool-neutral wording in shared rule bodies whenever possible. Codex reuses the same markdown body in generated skills, so IDE-only affordances should stay out of shared guidance unless they are accurate for every generated output.

Example:
```markdown
## {{TOOL}}-Specific Guidelines

- Let {{TOOL}} handle import organization
- Files are located in {{TOOL_DIR}}/rules/*{{TOOL_EXT}}
```

## Generated Files

The script generates three sets of files:

- **`.cursor/rules/*.mdc`** - Cursor IDE rules (uses `globs:` frontmatter)
- **`.claude/rules/*.md`** - Claude Code rules (uses `paths:` frontmatter)
- **`AGENTS.md`** - Repo-root instructions, read by Codex, Cursor, and Claude Code
- **`.agents/skills/*/SKILL.md`** - Codex skills built from selected coding rules
- **`.claude/skills/*/` and `.agents/skills/*/`** - Claude and Codex skills built from `skills/`

Generated outputs are tracked in git for team convenience.
Regeneration is authoritative: it rewrites expected outputs and deletes stale generator-owned files.
Use `AGENTS.override.md` or local user skills for Codex-only overrides that should stay untracked.

## Skills

Each folder in `skills/` is one skill: a `SKILL.md` plus any supporting files. The generator copies it to `.claude/skills/<name>/` and `.agents/skills/<name>/`.

- `SKILL.md` frontmatter takes `description` and any Claude skill keys such as `allowed-tools`, `argument-hint`, or `disable-model-invocation`. The folder name becomes the skill `name`. Codex outputs keep only `name` and `description`.
- Files under the skill's `agents/` folder, such as `agents/openai.yaml`, go to the Codex copy only.
- Supporting files keep their executable bit.
- The generator owns `.claude/skills/` and `.agents/skills/` completely. A skill folder without a source is deleted.
- A skill cannot share a name with a `codex_skill: true` rule.

## Available Rules

- `atlassian-module.md` - Atlassian module structure and design considerations
- `helm-deployment.md` - Helm deployment guidance pointing to `helm/skills/nro-helm/SKILL.md`
- `insights-module.md` - Insights module guidance pointing to `modules/insights/README.md`
- `maestro-cluster-id-sunset.md` - cluster_id phase-out rule
- `maestro-go-rules.md` - Go development guidelines
- `maestro-html-rules.md` - HTML template guidelines
- `maestro-js-ts-rules.md` - JavaScript/TypeScript guidelines
- `maestro-kubernetes-node-identity.md` - Kubernetes module node instance identity
- `maestro-runbooks.md` - Runbooks development rules
- `maestro-sql-rules.md` - SQL and database guidelines
- `touchless-layers.md` - touchless package layer rules
- `root.md` - Repo-root instructions template for `AGENTS.md`
