---
description: Remediation Orchestrator Helm deployment guidance
patterns:
  - helm/**
codex_skill: true
---
# Helm Deployment

> Use the deployment guidance shipped with the independent `nro_helm` module.

Paths below are relative to the source repository root.

- Before changing files under `helm/`, read
  `helm/skills/nro-helm/SKILL.md`. Keep detailed Helm
  guidance in that portable skill.
- Run Helm's Bazel commands from `helm/`, the
  independent module's root. Follow `helm/VALIDATION.md`
  for focused tests and the full suite.
