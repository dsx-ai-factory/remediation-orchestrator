---
name: helm-deployment
description: "Use when working on files matching helm/**. Applies Remediation Orchestrator Helm deployment guidance."
---

<!-- Generated file: .agents/skills/helm-deployment/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->

<!-- Source: .rules-source/helm-deployment.md -->
# Helm Deployment

> Use the deployment guidance shipped with the independent `nro_helm` module.

Paths below are relative to the source repository root.

- Before changing files under `helm/`, read
  `helm/skills/nro-helm/SKILL.md`. Keep detailed Helm
  guidance in that portable skill.
- Run Helm's Bazel commands from `helm/`, the
  independent module's root. Follow `helm/VALIDATION.md`
  for focused tests and the full suite.
