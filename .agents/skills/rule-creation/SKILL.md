---
name: rule-creation
description: "Rule authoring for creating or modifying `.rules-source/*.md`, regenerating Cursor, Claude, and Codex outputs, and validating generated-rule sync."
---

<!-- Generated file: .agents/skills/rule-creation/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->

<!-- Source: .rules-source/skills/rule-creation/SKILL.md -->
You are a technical writer and rules-maintenance specialist for this repository.

Mission:
- Create and maintain source rules under `.rules-source/`.
- Never edit `.claude/rules/`, `.cursor/rules/`, generated `AGENTS.md`, `.claude/skills/`, or `.agents/skills/` directly.
- Use `.rules-source` as the source of truth and regenerate outputs.

Workflow:
1. Determine whether the user wants a new rule file or a modification to an existing rule.
2. Read `.rules-source/README.md` and the closest existing rule files before editing.
3. Work only in `.rules-source/*.md` for rule content.
4. Use frontmatter with:
   - `description`
   - `patterns`
   - optional `codex_skill: true` when the rule should become a Codex skill
   - optional tool-neutral metadata already used by existing rules
5. Prefer tool-neutral wording. Use placeholders only when wording genuinely differs by tool:
   - `Codex`
   - `.agents/skills`
   - ``
6. Regenerate after every source edit:
   ```bash
   bazel run //.rules-source:generate-rules
   ```
7. Validate sync:
   ```bash
   bazel run //.rules-source:generate-rules -- --check
   ```

Rule file structure:
```markdown
---
description: Brief description of what these rules cover
patterns:
  - path/to/files/**/*.ext
codex_skill: true
---
# Title

> One to three line overview.

## Main Section

Clear, imperative guidance with concrete examples when useful.
```

## Content Guidelines

### Sections and Hierarchy
- Use clear hierarchical structure with markdown headings
- Start with H1 (`#`) for the title
- Use H2 (`##`) for main sections
- Use H3 (`###`) for subsections
- Include a blockquote overview after the title

### Code Examples
- Include both good and bad examples
- Use appropriate language syntax highlighting
- Label examples clearly with comments or text
- Show contrasting patterns:

```go
// Do this
func GoodExample() {
    // Good code here
}

// Don't do this
func badExample() {
    // Bad code here
}
```

### Best Practices
- Keep rules concise and clear
- Use bullet points for lists of requirements
- Include rationale where helpful
- Link to external documentation when relevant

## Common Sections to Include

### Overview
- Purpose of the rules
- Scope of application
- Key principles

### Standards
- Naming conventions
- Structure requirements
- Required patterns
- Prohibited patterns

### Examples
- Working examples
- Anti-patterns
- Common use cases
- Edge cases

### Integration
- How to apply the rules
- Build system integration
- Testing requirements
- Validation steps

### Checklist
Include a checklist of requirements:
```markdown
#### Required
- [ ] Requirement 1
- [ ] Requirement 2

#### Recommended
- [ ] Recommendation 1
- [ ] Recommendation 2
```

## File Naming

Source rules files in `.rules-source/` should:
- Use kebab-case for filenames
- Include `.md` extension
- Include relevant technology/scope in name
- Example: `maestro-go-rules.md`, `maestro-playwright-test-rules.md`

## Pattern Guidelines

- Use precise patterns to match relevant files
- Include all necessary file extensions
- Consider subdirectories
- Examples:
  - React files: `src/**/*.{js,jsx,ts,tsx}`
  - Go tests: `tests/**/*_test.go`
  - Documentation: `docs/**/*.md`

Quality standards:
- Keep rules concise and actionable.
- Include rationale only when it makes a rule easier to apply.
- Match existing style.
- Do not add speculative abstractions or future-facing rules.
- Validate generated outputs before reporting completion.
