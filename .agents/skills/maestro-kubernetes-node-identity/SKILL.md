---
name: maestro-kubernetes-node-identity
description: "Use when working on files matching modules/kubernetes/**/*.go, schema/*kubernetes*.sql. Applies Kubernetes module node instance identity (UID vs name)."
---

<!-- Generated file: .agents/skills/maestro-kubernetes-node-identity/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->

<!-- Source: .rules-source/maestro-kubernetes-node-identity.md -->
# Kubernetes Node Instance Identity

> Within the Kubernetes module, a **node instance** is identified by its Kubernetes **UID**, not its hostname. Node **name** is the API handle for scheduling, cordon, taint, and other mutations.

## Rules

- Use `Node.UID` (or `NodeInstance`) for DB primary keys, workflow deduplication, and durable intent/tombstone state.
- Use `Node.Name` only at the K8s API boundary and in Starlark parameters where operators naturally refer to hostnames.
- Same UID returning after a brief outage is the **same** node instance.
- Same hostname with a **new** UID is a **new** node instance (fresh idle-blocker auto-activation, new cordon/taint workflow ID).
- Skip nodes with empty UID in sync and inventory paths (consistent with noderegistry population).
- Do not add new name-keyed persistent state in `modules/kubernetes/`.

## Workflow ID pattern

Include a truncated node UID in callback workflow IDs, matching CR/ExtRR handlers:

```go
// ✅ Do this
func GetOnCordonWorkflowID(scriptName, entrypointName, nodeName, nodeUID string) string {
    return fmt.Sprintf("%s-%s-%s-%s", prefix, entrypointName, nodeName, truncateNodeUID(nodeUID))
}

// ❌ Don't do this — hostname-only IDs collapse distinct node instances
func GetOnCordonWorkflowID(scriptName, entrypointName, nodeName string) string {
    return fmt.Sprintf("%s-%s-%s", prefix, entrypointName, nodeName)
}
```

## Idle-blocker intent

- Primary key: `(tenant_uuid, cluster_name, node_uid)`.
- Store `node_name` for pod scheduling; update it on reconcile when the name changes.
- Prune only **active** intents (`released_at IS NULL`) for UIDs absent from the current cluster snapshot.
- Never prune released tombstones during sync.

## Upgrade: migration 179 (`kubernetes_nodes` UID identity)

Migration `179_kubernetes_nodes_uid_identity.sql` deletes `kubernetes_nodes` rows where `uid` is NULL or empty, then makes `uid` NOT NULL and changes the unique key to `(tenant_uuid, cluster_name, uid)`.

This delete is intentional. Those rows pre-date UID collection (migration 174) and cannot be upgraded in place. Rollback restores schema constraints only; deleted rows are not recovered.

**Recovery after deploy:** the kubernetes module scheduled sync (`kubernetes/sync_nodes`, driven by `[modules.kubernetes] sync_nodes_interval`, default 5m) repopulates `kubernetes_nodes` from the cluster API via upsert on `(tenant_uuid, cluster_name, uid)`. Expect inventory to return within one sync interval. Noderegistry's `populate_node_registry` workflow refreshes `datacenter_nodes` from the same K8s inventory on its own schedule; it does not read `kubernetes_nodes`.

**Pre-flight (optional):**

```sql
SELECT count(*) FROM kubernetes_nodes WHERE uid IS NULL OR uid = '';
```

A non-zero count is expected when upgrading from code that ran before UID sync; those rows are replaced on the next kubernetes sync, not preserved.

**State impact:** nothing references `kubernetes_nodes.id`. Durable state keyed by node UID (e.g. `kubernetes_idle_blocker_intent`) survives for the same Kubernetes node instance. Live cluster fields (taints, cordon state, domain label from node labels) are refreshed from the API on sync.

Last updated: 2026-06-30
