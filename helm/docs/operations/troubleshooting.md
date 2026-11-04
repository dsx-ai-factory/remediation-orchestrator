# Troubleshooting

Use this page to find the stage at which an installation, sync or upgrade failed, and
the correction for it.

## Select the installation

Diagnose the installation you deployed. Select its cluster
([Select the cluster](../configuration/environments.md#select-the-cluster)) and set
`nro_namespace` to its namespace: your state file's `namespace` for a shared
installation, or `remediation-orchestrator` for the local stack. For example, for the
local kind stack:

```sh
# Select the local kind cluster; use your installation's context instead.
kubectl config use-context kind-remediation-orchestrator
# The namespace of the installation; use your state file's namespace on a shared cluster.
nro_namespace=remediation-orchestrator
```

Then collect its state:

```sh
# Show pod, Job and volume claim status.
kubectl -n "$nro_namespace" get pods,jobs,pvc
# Show recent events, oldest first.
kubectl -n "$nro_namespace" get events --sort-by=.metadata.creationTimestamp
# Show NRO's latest log lines.
kubectl -n "$nro_namespace" logs deploy/remediation-orchestrator --tail=100
```

Use the tables below to find the stage that failed, then the matching symptom.

## Preparation and rendering

| Symptom | What to check |
| --- | --- |
| Bazel cannot find the image target | Run the build from the application source root, or use the `@nv_maestro` label from a dependent module ([Build the NRO image](../../../docs/docs/deployment/images.md#build-the-nro-image)) |
| Bazel fails to compile cgo code | Check that a Linux C/C++ toolchain is available for the selected architecture ([Toolchain and architecture](../../../docs/docs/deployment/images.md#toolchain-and-architecture)) |
| `python3`, `helm`, `helmfile` or `kubectl` not found, or an older version runs | Follow [native tool installation](../reference/tools.md#install-native-tools), check `PATH` and the version commands, and select kubectl for the target cluster |
| A Helmfile command fails before anything installs | The message usually names the key and the fix; [Validation messages](#validation-messages) explains the ones that need context |
| Releases installed on the wrong cluster | For `dev`, check `kubectl config current-context` before syncing. For `-e local`, unset `HELMFILE_KUBE_CONTEXT`, which overrides its pinned context ([Select the cluster](../configuration/environments.md#select-the-cluster)) |

## Images, storage and gates

A **presync gate** is a check Helmfile runs before installing or upgrading a release. Its
failure stops that release before the change is applied.

| Symptom | What to check |
| --- | --- |
| `ErrImageNeverPull` locally | Load `remediation-orchestrator:local` with `kind load docker-image remediation-orchestrator:local --name remediation-orchestrator`, or your tool's import ([Use another local cluster](../quick-start/local-k8s.md#use-another-local-cluster)) |
| Local pods still run the previous build | Restart the Deployment after `kind load` ([Rebuild and redeploy](maintenance.md#rebuild-and-redeploy)) |
| `ImagePullBackOff` on a shared cluster | Check the repository and tag or digest, registry connectivity, and `imagePullSecrets` ([Create the namespace and Secrets](../quick-start/shared-k8s.md#3-create-the-namespace-and-secrets)) |
| A database pod or PVC stays pending | Check the StorageClass, available storage and pod events. Set `storageClass` to a class that provisions volumes, or `""` for the cluster default ([State keys](../configuration/environments.md#state-keys)) |
| `sync` stops at a presync gate | The hook output names the failing check. A NotFound for the CRD `clusters.postgresql.cnpg.io` means that CRD is missing from the selected cluster. Confirm the cluster context, then check the CloudNativePG installation. If no operator exists, install one or set `cnpg.install: true`. Changing the operator namespace or Deployment name does not supply a missing CRD ([Use an existing CloudNativePG operator](../configuration/services.md#use-an-existing-cloudnativepg-operator)) |
| CNPG operator Deployment NotFound | Set `cnpg.operatorNamespace` and `cnpg.operatorDeployment` to the existing operator's namespace and Deployment name ([Use an existing CloudNativePG operator](../configuration/services.md#use-an-existing-cloudnativepg-operator)) |
| CNPG operator image mismatch | Check `cnpg.expectedImage`, `cnpg.operatorNamespace` and `cnpg.operatorDeployment`, and confirm that the operator is compatible with the pinned database charts ([Use an existing CloudNativePG operator](../configuration/services.md#use-an-existing-cloudnativepg-operator)) |

## Bootstrap, application and login

**Bootstrap** runs the NRO database migration and Temporal prerequisite Jobs before
Helmfile installs or upgrades NRO. Use the Job and container logs to distinguish a
dependency that is unreachable from a migration or prerequisite task that failed.

| Symptom | What to check |
| --- | --- |
| `sync` waits at bootstrap | Inspect the bootstrap pod and its init-container logs with the commands after this table. For an external service, check `database.existingSecret`, `temporal.address`, network reachability and any [database TLS files](../configuration/services.md#connect-to-postgresql-over-tls). With `temporal.management: verify`, the namespace and search attributes must already exist ([Use existing backing services](../configuration/services.md#use-existing-backing-services)) |
| Dex redirect mismatch or login loop | Confirm that the browser URL matches `publicUrl` and that the registered callback is `publicUrl/auth/callback`. Check that Dex's issuer matches `auth.dex.issuerUrl` or its default ([Dex sign-in](../quick-start/shared-k8s.md#dex-sign-in)) |
| Telemetry export errors | In `managed` mode, check the `nro-collector` pod and its Service on port 4318. In `external` mode, check your endpoints. In `none` mode, the errors are expected unless something listens at the binary's default target ([Use existing backing services](../configuration/services.md#use-existing-backing-services)) |

By default, the migration Job starts with an init container. This startup task must
finish before the Job's main task runs: `wait-postgres` and then `migrate`. The Temporal
Job has a single container, `temporal`, which retries its own commands. To investigate a
bootstrap failure, list the pods, then describe the failing one:

```sh
# List the bootstrap pods.
kubectl -n "$nro_namespace" get pods -l app.kubernetes.io/instance=nro-bootstrap
# Show the failing pod's events and container states.
kubectl -n "$nro_namespace" describe pod BOOTSTRAP_POD
```

The description lists the pod's containers and whether each started. Request the init
container's logs first, and the main container's logs only if it started. If readiness
was disabled, the pod has no init container. For a migration pod:

```sh
# Print the readiness init container's logs.
kubectl -n "$nro_namespace" logs BOOTSTRAP_POD -c wait-postgres
# Print the migration's logs, only if that container started.
kubectl -n "$nro_namespace" logs BOOTSTRAP_POD -c migrate
```

For a Temporal pod:

```sh
# Print the Temporal prerequisite script's logs.
kubectl -n "$nro_namespace" logs BOOTSTRAP_POD -c temporal
```

After fixing the cause, rerun the Jobs with a new `bootstrap.runToken`
([Upgrade](maintenance.md#upgrade)).

A failed Job stays in the namespace after a successful retry, so it can mislead a later
diagnosis. Once its replacement has completed, delete the failed Job by name. This also
deletes its pods and their logs:

```sh
# Delete the failed Job left by the earlier attempt.
kubectl -n "$nro_namespace" delete job FAILED_JOB
```

If the Helm health test passes but browser access fails, check the route to `publicUrl`
and the selected [authentication mode](../configuration/access.md#choose-an-authentication-mode).
The test requests `/status` through the internal Service; it does not test public
routing, sign-in or administrator permissions.

## Validation messages

Most messages name the key and the fix, so this table lists only the ones that need more
context. A Helmfile check prints its message after `error calling fail:`. The NRO chart
prints its message after Helm's `execution error at (...)`.

Chart messages use the chart's own key paths. `auth`, `config` and `temporal.auth` use
the same paths in state. Chart-only settings such as `networkPolicy` and `ingress` belong
under the `remediation-orchestrator` passthrough. For settings the stack wires, such as
`image` or `database.existingSecret`, use the owning top-level state key instead.
[State keys](../configuration/environments.md#state-keys) and
[Tune the charts through passthroughs](../configuration/environments.md#tune-the-charts-through-passthroughs)
describe where each key belongs.

| Message starts with | Detected by | Cause and fix |
| --- | --- | --- |
| `state: at '<path>': <reason> (helmfile/state.schema.json)` | Helmfile, core state schema | `<path>` is a JSON pointer into the state: `/cnpg/install` is the key `cnpg.install`, and `/` is the top level. Every finding prints, sorted. `additional properties '<key>' not allowed; the keys are ...` indicates a misspelt key, or an NRO chart value such as `ingress` written at the top level instead of under `remediation-orchestrator`. `got string, want boolean` or `want integer` indicates a quoted value; remove the quotes. `got string, want object` means the key needs nested keys, not a single value |
| `values don't meet the specifications of the schema(s)`, then `remediation-orchestrator:` and `- at '<path>'` | NRO chart schema | A value does not match the NRO chart's schema. `<path>` is a JSON pointer into the chart's values. `/auth/...` and `/config/...` are the state's `auth` and `config`. Other values come from either the stack's state mappings or the `remediation-orchestrator` passthrough; use the owning state key for protected paths. For example, `at ''` with `additional properties 'ingres' not allowed` is a misspelt `remediation-orchestrator.ingress`. A misspelt `auth` or `config` key also fails here, not on `build`. Helmfile prints its command and environment above the error |
| `extension-schema-check: helm is required to validate a state schema` | Helmfile, schema run | The schema checks run Helm from `PATH` or `HELMFILE_HELM_BINARY`; `--helm-binary` does not reach them ([Install native tools](../reference/tools.md#install-native-tools)) |
| `cnpg.install: true installs the operator for managed databases`, or `<key> is used only with <mode>` | Helmfile | A half-finished switch between `managed` and `external`; see [Use existing backing services](../configuration/services.md#use-existing-backing-services) |
| `upstream image must be repository:tag (registry ports are supported; digest references are not)` | Helmfile | The message names no key: an image in `locks/upstream.lock.json` that the managed Temporal chart reads is a digest or lacks a tag. Restore the lock entry as `repository:tag`; mirror images through `upstreamImages` instead |
| `temporal.values.<path> sets a Helm lifecycle annotation` | Helmfile | Remove the `helm.sh/*` or `meta.helm.sh/*` key; the stack owns them ([Tune the charts through passthroughs](../configuration/environments.md#tune-the-charts-through-passthroughs)) |
| `CNPG operator gate: <step> failed or did not finish within the <N>s readiness deadline (readiness.timeoutSeconds)` | CNPG presync gate | `<step>` is a CRD becoming Established, the operator Deployment's rollout, or reading its image. kubectl's error prints above it for CRD and rollout failures, but not for image-read failures. Fix the operator; raise `readiness.timeoutSeconds` only if it is just slow |
| `CNPG operator image mismatch in Deployment <ns>/<deployment>: found <image>, expected <image>` | CNPG presync gate | Check `cnpg.expectedImage`, `cnpg.operatorNamespace` and `cnpg.operatorDeployment`. Change `cnpg.expectedImage` only after validating that operator version with the pinned database charts |
| `CNPG admission webhook was not ready within the <N>s readiness deadline (readiness.timeoutSeconds); missing: <list>` | CNPG presync gate | The list names what is missing: a ready endpoint of `cnpg-webhook-service`, or a CA bundle of the mutating or validating webhook configuration. Check the operator pod and its certificates |
| `PostgreSQL gate: CNPG Cluster <ns>/<cluster> did not become Ready within` or `is Ready but records no status.currentPrimary` | PostgreSQL presync gate | Run the `kubectl describe` command the message names, and check storage, image and pod events |
| `PostgreSQL gate: Secret <ns>/<secret> needs base64 keys uri, username and password` or `has a username other than the expected database owner` | PostgreSQL presync gate | The Secret must be the owner's CNPG application Secret, `<cluster>-app`; the username found is not printed |
| `PostgreSQL gate: SELECT 1 as <owner> on database <db> through Service <ns>/<cluster>-rw (run in pod <pod>) did not succeed within` | PostgreSQL presync gate | Check the named Secret's credentials, access to the named database, and the `<cluster>-rw` Service and its endpoints. The gate runs the query from the primary pod; check its events and network access. Child SQL output is suppressed to keep credentials out of diagnostics |
| Container start error for `/bin/database-ready`, or `database-ready accepts only --timeout-seconds, --wait-seconds and --interval-seconds with positive integers` | Bootstrap migrate Job, init container `wait-postgres` | Rebuild the NRO application image from this revision and update its reference ([Build the NRO image](../../../docs/docs/deployment/images.md#build-the-nro-image)) |
| `PostgreSQL readiness requires MAESTRO_DB_CONNECTION_STRING` or `invalid PostgreSQL readiness connection configuration`, followed by `check Secret <ns>/<name> key <key>` | Bootstrap migrate Job, init container `wait-postgres` | The Secret key is empty or pgx rejects the connection string. Correct the named Secret and referenced [TLS files](../configuration/services.md#connect-to-postgresql-over-tls), then change `bootstrap.runToken` (`runToken` with plain Helm) to rerun the Job |
| `PostgreSQL authenticated SELECT 1 did not succeed within <N>s (readiness.timeoutSeconds); check Secret <ns>/<name> key <key>` | Bootstrap migrate Job, init container `wait-postgres` | Check the named Secret, the database it names and its TLS files. In this message, `readiness.timeoutSeconds` is the bootstrap chart value, which Helmfile sets from the state key `bootstrap.readiness.timeoutSeconds` (300 s). The top-level state key `readiness.timeoutSeconds` is the presync gate deadline and does not change it |
| `Timed out during <phase> for namespace <ns> at <address>; last error:` | Bootstrap Temporal Job | The last CLI error follows it. Check `temporal.address` and the Temporal credentials first: every CLI failure, including a wrong credential, is retried until the deadline. A failed `namespace describe` does not prove the namespace is missing. If it is missing, ask the service owner to create it, or use `temporal.management: manage` only when bootstrap is authorized to create the namespace and search attributes |
| `Search attribute <name> has type '<type or none>', expected Keyword (<mode> mode)` or `already exists and has different type` | Bootstrap Temporal Job | An attribute is missing or has another type. Create the missing ones, or use `manage`; a conflicting type must be resolved by the Temporal service owner ([Temporal prerequisites](../../charts/remediation-orchestrator-bootstrap/README.md#temporal-prerequisites)) |

## Next steps

- After a correction, rerun the render and sync:
  [Render, deploy and verify](../quick-start/shared-k8s.md#5-render-deploy-and-verify)
  or [Create the cluster and install](../quick-start/local-k8s.md#create-the-cluster-and-install).
- Rerun bootstrap after an external fix, or roll back: [Upgrade](maintenance.md#upgrade).
- Known limits of the stack: [Design](../../DESIGN.md#known-limits).
