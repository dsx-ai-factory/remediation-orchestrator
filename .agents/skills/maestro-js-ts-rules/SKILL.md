---
name: maestro-js-ts-rules
description: "Use when working on files matching **/*.ts, **/*.tsx, **/*.js, **/*.jsx, **/*.html. Applies typescript/javascript."
---

<!-- Generated file: .agents/skills/maestro-js-ts-rules/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->

<!-- Source: .rules-source/maestro-js-ts-rules.md -->
General TypeScript/JavaScript Rules
- Prefer failing fast over conditionals that swallow errors
   - If we are expecting something to be on `window` or `globalThis` but it is not, this indicates a bad setup failure bug. Let the logic throw an error. Do not silently `return` because that makes the bug much harder to fix.
- Prefer named function expressions instead of anonymous function expressions or arrow functions assigned to variables (unless you need `this`). This applies to object literals as well
- Prefer explicit `return` in arrow functions vs. implicit return syntax for easier reading/changability.
- Use `type`s instead of `interface`s where possible and utilize TypeScript's utility `type`s as well (e.g., `Omit`, `Pick`, etc.).
- Prefer inline types in functions instead of separate declaring a `type` if the types are only used in a single spot.

Remediation Orchestrator UI-specific Rules
- [maestro_global.ts](/ui/webcomponents/maestro_global.ts) has a handful of usability helpers you can use when implementing common functionality (displaying modals, copying to clipboard, etc.). Use these over writing new functionality to ensure UI/UX behavior is consistent.
