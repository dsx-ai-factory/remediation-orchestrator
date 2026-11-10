---
name: touchless-layers
description: "Use when working on files matching modules/screentest/touchless/**. Applies Layer rules for the touchless screen test pipeline package."
---

<!-- Generated file: .agents/skills/touchless-layers/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->

<!-- Source: .rules-source/touchless-layers.md -->
# Touchless Layers

> The package README's layer map is the source of truth. Read `modules/screentest/touchless/README.md` before changing the package.

## Placing Files

A new production file gets a place in the README's layer map and a seat in `platform_imports_test.go`: `plannerImports` for a planner (with its allowed imports), `nonPlannerFiles` otherwise. The test fails until the file has a seat.

## Layer Rules

- Planners decide: facts in, actions out. They take no `workflow.Context` and import only the standard library and the packages `plannerImports` lists for them.
- The executor (`mechanics.go`) switches on action kind and calls capabilities. It builds no messages or reason text except its own failure notices.
- Wrappers implement capabilities and make no pipeline decisions. Messages and reason text (and contracts) sent to a platform are built in the capability that owns it.
- A composition that reads classifier or discovery state to change a planner's output means the planner is missing an input. Add the input to the planner.
- Platform modules are imported only by their prefixed files (`slurm_`, `bcm_`), as `platform_imports_test.go` enforces.

## Engine Conventions

- No silent defaults for per-entity declarations. When a spec omits something every phase or role must declare, loading fails with an error that names it. Only universal knobs take defaults.
- Print and metrics failures never fail a tick, and no decision reads them. Pin that with a fake that returns an error.
- Fix a bug in the one function that answers the question. Do not add a second helper beside it; consolidate, and pin the fix with a test.
- Platform logic stays in the platform's files. Core code never branches on a platform's names or states; it reads the wrapper's classification and roles instead.
