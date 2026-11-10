---
name: maestro-cluster-id-sunset
description: "Use when working on files matching **/*.go, **/*.sql, **/*.star. Applies phase-out rule for cluster_id references in Go, SQL, and Starlark."
---

<!-- Generated file: .agents/skills/maestro-cluster-id-sunset/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->

<!-- Source: .rules-source/maestro-cluster-id-sunset.md -->
# Sunset cluster_id

`cluster_id` originated as the Slurm multi-cluster discriminator — see
`modules/slurm/config.go`, where `managed_cluster_ids` (plural) is
already deprecated in favor of a single `cluster_id` per deployment. Now that
tenant scoping has landed (`tenant_uuid` on `datacenter_nodes`, persistent
workflows, Slurm reads/writes, and the knowledge graph), `cluster_id` no
longer carries any scoping meaning of its own and is being removed.

Do not introduce new `cluster_id` references.

## Scope of the rule

- Do not add new Go fields, struct members, JSON or `db` tags, function
  parameters, or test fixtures named `cluster_id`, `ClusterID`, `ClusterId`,
  or `clusterId`.
- Do not add new SQL columns, indexes, queries, or constraints that filter,
  group, or join on `cluster_id`.
- Do not add new Starlark workflow code that takes `cluster_id` as an
  argument or threads it through workflow context. In particular, do not add
  fresh callers of `slurm.get_cluster_id()` or the top-level `cluster_id()`
  builtin in new shared helpers or scripts.
- Sometimes it's necessary to call `slurm.get_cluster_id()` or 
  `slurmModule.GetClusterID()` in order to get a parameter to pass to an 
  existing function that requires one.  This should be done as close as 
  possible to the call site that needs it.
- Existing references in schema migrations, integration tests, legacy Slurm
  plumbing, and shared Starlark helpers can stay until those areas are
  converted. Touch only what your task requires; do not retrofit unrelated
  call sites in the same MR.

## No replacement

There is no direct replacement. Tenant scoping (`tenant_uuid`) covers what
`cluster_id` used to express, so where the value is still wired up it is
increasingly ignored — and the column and Go fields will be deleted entirely
once the long tail clears. Adding new `cluster_id` references means writing
code that will be deleted in the next sweep.

If a piece of work seems to require a new `cluster_id` reference, it is a
sign that the surrounding code still needs to be tenant-scoped — flag that
in review rather than threading `cluster_id` further.
