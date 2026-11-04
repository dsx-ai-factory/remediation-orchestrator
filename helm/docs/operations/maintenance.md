# Update and remove deployments

Use this page to change an installed stack: rebuild a local image, upgrade, preview
changes, deliver workflow scripts or remove releases.

A **release** is one named chart installation, such as `remediation-orchestrator` or
`nro-db`. The `nro-bootstrap` release runs Jobs that migrate NRO's database and prepare
Temporal before Helmfile installs or upgrades the application.

## Before you change a deployment

On every command here, use the environment, ordered state files, cluster context and
namespace the deployment was installed with:

- **Environment and state files.** The shared examples use `-e dev` with
  `--state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml"`; substitute
  your own environment name and state files, in the same order. The local examples use
  `-e local`, plus any state file or `--state-values-set` override you installed with,
  such as a changed `publicUrl`.
- **Cluster.** Select the context and clear overrides as in
  [Select the cluster](../configuration/environments.md#select-the-cluster), and confirm
  `kubectl config current-context` before each `sync` or `destroy`. For `-e local` on any
  cluster other than `kind-remediation-orchestrator`, including a kind cluster with
  another name, repeat its `--kube-context` override
  ([Use another local cluster](../quick-start/local-k8s.md#use-another-local-cluster)).
- **Namespace.** Plain `kubectl` and `helm` commands for a shared installation use
  `$nro_namespace`; set it to the exact `namespace` value in your state file:

  ```sh
  # The namespace your state file names; use your own.
  nro_namespace=remediation-orchestrator-dev
  ```

  The local stack always uses `remediation-orchestrator`.

Run Helmfile commands from the Helm module root, the directory holding `helmfile/`.

## Rebuild and redeploy

These steps update the local stack after a change to NRO. From the Helm module root,
record its location before changing to the application source root. In a public clone,
the application source root is its parent; for other layouts, use
[Build the NRO image](../../../docs/docs/deployment/images.md#build-the-nro-image).

```sh
# Record the Helm module root while you are in it.
nro_helm_dir="$PWD"
# Change to the application source root, the directory holding cmd/maestro/.
cd "$nro_helm_dir/.."
```

From the application source root, rebuild:

```sh
# Rebuild the image and load it into Docker as maestro:latest.
bazel run //cmd/maestro:maestro.image.local_load
```

Then return to the Helm module root, retag, reload, sync and restart:

```sh
# Return to the Helm module root.
cd "$nro_helm_dir"
# Give the new image the reference the local environment expects.
docker tag maestro:latest remediation-orchestrator:local
# Copy the new image onto the kind nodes.
kind load docker-image remediation-orchestrator:local --name remediation-orchestrator
# Apply any chart or state changes.
helmfile -f ./helmfile -e local sync
# Restart NRO so its pods use the new image.
kubectl -n remediation-orchestrator rollout restart deploy/remediation-orchestrator
```

With `pullPolicy: Never`, the node uses whatever image `kind load` last placed under the
`local` tag. Loading a new image under the same reference does not change the rendered
pod or Job specs. If their other inputs are unchanged, `sync` leaves running pods and
completed bootstrap Jobs in place. The restart picks up the new image.

If your change adds database migrations, add
`--state-values-set-string bootstrap.runToken=<new value>` to the `sync` command, with a
different value each time, so the migration Job runs again. The `-string` form keeps a
number such as `2` a string, which the state schema requires.

Helmfile does not remember a token given on the command line. A later `sync` without it
uses the token from your state files, or the empty default if none is set. A different
token changes the Job names and reruns the enabled bootstrap Jobs. Keep passing your
latest token, or save it as `bootstrap.runToken` in an optional local state file passed
with `--state-values-file`.

For a kind cluster with another name, pass `--name <cluster>` to `kind load`. On another
local cluster tool, use its image import in place of `kind load`. In both cases, add your
context override to the `sync`.

## Upgrade

Publish a new image tag or digest
([Build and publish your image](../../../docs/docs/deployment/images.md#build-and-publish-your-image)), update your
state file, and run the same `sync` command you installed with. Changed bootstrap Job
specifications create new Jobs; unchanged completed Jobs do not run again.

```sh
# Render the upgraded state for review; this must succeed first.
helmfile -f ./helmfile -e dev \
  --state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml" \
  template > /tmp/remediation-orchestrator-dev.yaml
# Apply the upgrade.
helmfile -f ./helmfile -e dev \
  --state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml" sync
```

After `sync` succeeds, repeat the checks for your installation type, keeping this
installation's namespace and context:
[Check and open NRO](../quick-start/local-k8s.md#check-and-open-nro) for a local
installation, or
[Render, deploy and verify](../quick-start/shared-k8s.md#5-render-deploy-and-verify) for a
shared one. For an authenticated installation, also check browser sign-in and intended
administrator access; the Helm health test does not exercise them.

Bootstrap finishes before Helmfile upgrades the remediation-orchestrator release, so the
old NRO can still be running during migrations. For an incompatible schema change, take
a database backup and stop the old workers before syncing. The `Recreate` strategy stops
old NRO pods before starting new ones; it does not stop them before bootstrap.

`helm -n "$nro_namespace" rollback remediation-orchestrator <revision>` rolls back only
that release. It cannot reverse database migrations.

Under Helmfile, a failed bootstrap pod is retried once
(`bootstrap.jobs.backoffLimit: 1`), and the failed Job is kept for inspection. To retry
after fixing a credential or other external condition without changing the Job
specification, pass a new token as below. Then save it as `bootstrap.runToken` in the
state file so later syncs keep it:

```sh
# Rerun the bootstrap Jobs under a new token.
helmfile -f ./helmfile -e dev \
  --state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml" \
  --state-values-set-string bootstrap.runToken=retry-1 sync
```

Do not change `temporal.historyShards` against retained Temporal data. A Temporal upgrade
reruns the [schema hook](../configuration/services.md#temporal-schema-migration) before
the servers roll, and a rollback does not revert the schema. 

## Optional diff and apply

`diff` compares releases against a cluster, and `apply` performs that comparison
before syncing changes. Both need [helm-diff](https://github.com/databus23/helm-diff)
in addition to Helmfile. This checkout does not pin helm-diff or install it for
automated tests. Install a plugin version compatible with your selected Helm version and
verify it before using these commands; Helm 4 requires a Helm-4-compatible plugin.

`apply` is supported for a healthy stack. After any failed release, recover with `sync`:
helm-diff compares against the latest stored revision, including a failed one, so `apply`
with unchanged values can skip a release whose pre-upgrade hook failed, such as
`nro-temporal` after a failed
[schema hook](../configuration/services.md#temporal-schema-migration).

Once verified, keep the same environment, ordered state files and context as for
`sync`, for example from the Helm module root:

```sh
# Show what sync would change.
helmfile -f ./helmfile -e dev \
  --state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml" diff
# Sync only the releases that differ.
helmfile -f ./helmfile -e dev \
  --state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml" apply
```

For the local stack, `helmfile -f ./helmfile -e local status` lists the installed
releases without the plugin.

## Deploy workflow scripts

The charts do not load scripts. For an interactive first workflow, follow
[Your First Script](../../../docs/docs/guides/first-scripts-checklist.md).
For ongoing delivery, deploy scripts through the script bundle API, normally
with `maestroctl scripts deploy` from a script repository's CI, as the
[script deployment guide](../../../docs/docs/guides/deploying-scripts.md)
describes. Map the deploying identity to the `script-uploader` role in each tenant it
deploys to.

## Remove the local deployment

To remove the remediation-orchestrator release and the bootstrap Jobs while keeping the
supporting services and data:

```sh
# Remove the NRO release.
helmfile -f ./helmfile -e local --selector component=remediation-orchestrator destroy
# Remove the bootstrap Jobs.
helmfile -f ./helmfile -e local --selector component=bootstrap destroy
```

`component=bootstrap` selects `nro-bootstrap` only ([Components](../reference/stack.md#components)).

The following commands remove every release while keeping the cluster. First confirm
that `kubectl config current-context` prints your local cluster's context
(`kind-remediation-orchestrator` for the supplied kind setup).

A full `destroy` removes the CNPG operator and the managed databases, and with them all
NRO and Temporal data. Each CNPG `Cluster` owns its PersistentVolumeClaims, so
Kubernetes deletes the claims when `destroy` removes the `nro-db` and `nro-temporal-db`
releases. On kind, the default StorageClass then deletes the volumes as well:

```sh
# Remove every release and the database data, keeping the cluster.
helmfile -f ./helmfile -e local destroy
# Confirm that no database volume claims remain.
kubectl -n remediation-orchestrator get pvc
```

The `remediation-orchestrator` and `cnpg-system` namespaces and the CNPG
CustomResourceDefinitions remain, and so do the `nro-temporal` hook objects that
[Uninstall](#uninstall) describes.

To discard the whole disposable cluster instead, follow
[Remove the local cluster](../quick-start/local-k8s.md#remove-the-local-cluster).

## Uninstall

These commands remove a shared installation. Confirm the context and set
`nro_namespace` as in [Before you change a deployment](#before-you-change-a-deployment).

To keep the databases and services, remove the remediation-orchestrator release and
bootstrap:

```sh
# Remove the NRO release.
helmfile -f ./helmfile -e dev \
  --state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml" \
  --selector component=remediation-orchestrator destroy
# Remove the bootstrap Jobs.
helmfile -f ./helmfile -e dev \
  --state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml" \
  --selector component=bootstrap destroy
```

`component=bootstrap` selects `nro-bootstrap` only ([Components](../reference/stack.md#components)).

To remove every release this Helmfile manages, including the managed database clusters
and, if this Helmfile installed it, the CloudNativePG operator, run the command below.
It deletes both managed databases and their data: each CNPG `Cluster` owns its
PersistentVolumeClaims, so removing the `nro-db` and `nro-temporal-db` releases deletes
the claims, whether or not the operator stays installed. Back up the databases first if
you need the data, or destroy only selected releases as above to keep it:

```sh
# Remove every release this Helmfile manages.
helmfile -f ./helmfile -e dev \
  --state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml" destroy
```

The CloudNativePG operator serves the whole cluster, so other installations may use the
one this Helmfile installed. Keep it while any of them still needs it. To do so, destroy
with `cnpg.install: false` in the state, which omits the `cnpg` release and leaves the
operator in place, or destroy only selected releases. Uninstall the operator with
`helm uninstall` once nothing uses it.

A Temporal ServiceAccount created with `temporal.values.serviceAccount.create` is a Helm
hook, so it also stays after a full `destroy`
([The Temporal ServiceAccount](../configuration/services.md#the-temporal-serviceaccount)).
Before you delete it, remove every workload that runs as it and review the RoleBindings
and other references to it:

```sh
# Confirm that the current context is the deployment's cluster.
kubectl config current-context
# Delete the account; substitute your serviceAccount.name if you set one.
kubectl -n "$nro_namespace" delete serviceaccount nro-temporal
```

A failed schema Job `nro-temporal-schema` can also stay after the `nro-temporal` release
itself is removed, by a full `destroy` or a `helm uninstall`
([retention](../configuration/services.md#temporal-schema-migration)). Destroying only
the NRO or bootstrap releases leaves `nro-temporal` installed; keep the Job then.

Collect the failed Job's diagnostics before you delete anything:

```sh
# Confirm that the current context is the deployment's cluster.
kubectl config current-context
# Confirm that nro-temporal is gone; this must report the release as not found.
helm -n "$nro_namespace" status nro-temporal
# Check whether the failed Job remains.
kubectl -n "$nro_namespace" get job/nro-temporal-schema --ignore-not-found
# Keep the failed Job's status, events and migration logs.
kubectl -n "$nro_namespace" describe job nro-temporal-schema
kubectl -n "$nro_namespace" logs job/nro-temporal-schema --all-containers --prefix
# Delete the Job.
kubectl -n "$nro_namespace" delete job nro-temporal-schema --ignore-not-found
```

External backing services are untouched. So is a release left in place by a
[mode switch](../configuration/services.md#use-existing-backing-services); remove such a
release with `helm uninstall`.

Whether the data outlives its claims depends on the StorageClass reclaim policy. With
`Delete`, the usual default, the volumes are deleted with the claims. With `Retain`, each
volume stays `Released` and keeps its data until you delete it:

```sh
# Confirm that no database volume claims remain.
kubectl -n "$nro_namespace" get pvc
# List volumes still bound to claims from this namespace.
kubectl get pv | grep " $nro_namespace/"
```

Delete a retained volume with `kubectl delete pv <name>` only when you intend to discard
its data.

## Next steps

- A sync, upgrade or removal fails: [Troubleshooting](troubleshooting.md).
- Change the state before the next sync:
  [Environments and state](../configuration/environments.md).
- Install again from scratch: [Shared K8s](../quick-start/shared-k8s.md) or
  [Local K8s](../quick-start/local-k8s.md).
