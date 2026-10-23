# NVIDIA Remediation Orchestrator bootstrap

Bootstrap means preparing dependencies before you install or upgrade the NVIDIA
Remediation Orchestrator (NRO) server. By default, this chart creates two finite,
ordinary Kubernetes Jobs. One runs `/bin/maestro migrate` using your NRO image to apply
changes to NRO's database schema. The other creates or verifies the Temporal namespace
and search attributes that NRO uses to organize and find workflow executions.

It installs no databases, Temporal server, Kubernetes roles, or Helm hooks.
All resources live in the Helm release namespace. The ServiceAccount and Pods
disable Kubernetes API token mounting.

By default each enabled Job starts with a deadline-bounded readiness init container,
so the Job waits for its dependency even without Helmfile; `readiness.enabled: false`
removes them. Use `--wait --wait-for-jobs` to make Helm wait for the Jobs to complete.
See [Readiness](#readiness).

For Helmfile's coordinated installation, follow a
[quick start](../../README.md#install-the-stack); Helmfile can also use
[existing backing services](../../docs/configuration/services.md#use-existing-backing-services).
To manage the charts separately with plain Helm, prepare PostgreSQL and Temporal,
install this chart, then the [NRO chart](../remediation-orchestrator/README.md). Terms
such as DSN and pgx are defined in the
[glossary](../../docs/reference/stack.md#glossary);
[validation](../../VALIDATION.md) covers the repository checks.

| Resource | When it runs | What it needs |
| --- | --- | --- |
| Job `<base>-migrate-<hash>` | On install, and on any upgrade that changes its spec or `runToken`. It first waits for an authenticated PostgreSQL `SELECT 1`. `migrations.enabled: false` removes it. | Your NRO `image`, and `database.existingSecret`, which `migrations.existingSecret` overrides when set |
| Job `<base>-temporal-<hash>` | Same rule. It first waits for the Temporal frontend, then verifies, or in `manage` mode creates, the namespace and search attributes. `temporal.job.enabled: false` removes it ([Turning the Temporal Job off](#turning-the-temporal-job-off)). | `adminTools.image`, `temporal.address`, `temporal.namespace` and the credentials `temporal.auth.mode` names |
| ServiceAccount | Created with the release unless `serviceAccount.create: false` | Nothing; it has no permissions and no mounted token |

## Requirements

| Requirement | Detail |
| --- | --- |
| Helm | 3.19.4 or later, including Helm 4 (CI tests 3.19.4 and 4.3.0) |
| Kubernetes | 1.21 or later, per `kubeVersion: ">=1.21.0-0"` in `Chart.yaml` |

This chart supports the same Helm versions as the NRO chart it prepares for. Repository
checks use the pinned 4.3.0 by default, and the chart suite also runs with the pinned
3.19.4. The [validation limits](../../VALIDATION.md#limits) describe the tested
versions. Helm 4.0.0's `helm template` renders with Kubernetes 1.20 capabilities
by default and rejects the chart's 1.21 floor, so pass it `--kube-version 1.21.0` or
later. `Chart.yaml` cannot express a Helm version constraint, so
check `helm version` before installing. The stack's
[support matrix](../../docs/reference/tools.md#support-matrix)
covers the whole stack, which needs a newer cluster.

## Install

Prepare these before installing:

- The Kubernetes namespace, which `helm upgrade --install` does not create, and in it
  every Secret your values reference ([Database connection](#database-connection)).
- The databases, their connection Secrets, and Temporal's own server schemas. This chart
  never performs Temporal server schema migrations.
- With the default `verify` modes, the registered Temporal namespace and the five
  Keyword search attributes in [Temporal prerequisites](#temporal-prerequisites).
  A missing namespace makes readiness wait and then fail. Missing search attributes fail
  the prerequisite check. On a fresh Temporal service, an owner with
  namespace-registration and search-attribute creation permissions can select `manage`
  mode instead.

These values keep the default `temporal.auth.mode: none`, which connects over plaintext
gRPC without credentials. For a Temporal service that requires TLS or authentication,
add an `apiKey` or `mtls` block from [Temporal authentication](#temporal-authentication).

Save these values as `bootstrap-values.yaml` and replace the placeholders. They use the
same image reference and connection interface as the NRO chart:

```yaml
image:
  repository: registry.example.org/your-team/remediation-orchestrator
  tag: your-build
  digest: ""
  pullPolicy: IfNotPresent
imagePullSecrets:
  - name: registry-credentials
database:
  existingSecret: remediation-orchestrator-database
  connectionStringKey: uri
temporal:
  address: temporal-frontend.example.org:7233
  namespace: remediation-orchestrator
```

Check ownership before you run the command below. If the Helmfile stack already manages
`nro-bootstrap` in this namespace, the command upgrades that release with only
`bootstrap-values.yaml` and the chart defaults. That can change its Jobs, image and
connection settings. Those values remain until you run Helmfile `sync` again with the
installation's original environment, context, state files and overrides. For a
Helmfile-managed installation, change its state file instead.

Then select the intended cluster
([Select the cluster](../../docs/configuration/environments.md#select-the-cluster)) and install from the Helm
module root:

```sh
# Make the target cluster the current context.
kubectl config use-context CONTEXT
# Clear the override that would send Helm to another cluster.
unset HELM_KUBECONTEXT
# Install or upgrade bootstrap and wait for its Jobs to complete.
helm upgrade --install nro-bootstrap ./charts/remediation-orchestrator-bootstrap \
  --namespace remediation-orchestrator \
  -f bootstrap-values.yaml --wait --wait-for-jobs --timeout 12m
```

Any release name works. The resources' base name is the release name followed by the
chart name, unless the release name already contains the chart name. The base name is
truncated to 40 characters to keep Job names within 63 characters. The release
`nro-bootstrap` therefore gives the base name `nro-bootstrap-remediation-orchestrator-b`
and Jobs such as `nro-bootstrap-remediation-orchestrator-b-migrate-<hash>`.

The Helmfile installs this chart as `nro-bootstrap` and sets `fullnameOverride` to that
release name. Its Jobs are therefore `nro-bootstrap-migrate-<hash>` and
`nro-bootstrap-temporal-<hash>`. For the same names with plain Helm, add
`--set fullnameOverride=nro-bootstrap`.

For its managed Temporal server, the Helmfile sets both Temporal modes to `manage`. For
an external one, it sets both modes from the state key `temporal.management`. It also
sets `temporal.job.enabled` from the state key `temporal.bootstrapJob`; see
[Dependency and wiring](../../docs/reference/stack.md#dependency-and-wiring).

Deploy NRO only after this operation succeeds. Keep the NRO chart default
`database.migrateOnStartup: false`; see
[Database migrations](../remediation-orchestrator/README.md#database-migrations).

Serialize bootstrap runs against the same database in your delivery controller.
Quiesce old NRO workers and take backups before incompatible schema
upgrades. A Helm rollback cannot undo data migrations or Temporal history
changes. This chart never runs down migrations.

## Database connection

The database Secret contains a full PostgreSQL connection string, including
TLS parameters required by your database. Chart values and rendered manifests hold
the Secret reference; the connection string is read inside the pod.

Every Secret, pull Secret and ServiceAccount named here must be a resource in the
release namespace. As in the NRO chart, names use lowercase letters, digits, `-` and
`.`. The schema rejects anything else, including a `namespace/name` reference. Secret
keys such as `connectionStringKey` take letters, digits, `-`, `_` and `.`.

`migrations.existingSecret` and `migrations.connectionStringKey` optionally
select a separate DSN with schema management privileges. Otherwise the
migration uses `database`.

For PostgreSQL servers that need private trust roots or client certificates,
mount existing Secrets through `migrations.extraVolumes` and
`migrations.extraVolumeMounts`, then reference the files in the Secret's DSN:

```yaml
migrations:
  extraVolumes:
    - name: database-tls
      secret:
        secretName: database-client-tls
        defaultMode: 0440
  extraVolumeMounts:
    - name: database-tls
      mountPath: /database-tls
      readOnly: true
```

For example, the DSN can include `sslmode=verify-full`,
`sslrootcert=/database-tls/ca.crt`, `sslcert=/database-tls/tls.crt`, and
`sslkey=/database-tls/tls.key`. Configure equivalent NRO `extraVolumes`
and `extraVolumeMounts` if its DSN uses these same paths.

These bootstrap settings apply only to the migration Job. The `wait-postgres`
init container receives the same mounts. Kubernetes volume and mount fields
pass through as supplied.

Volume names `tmp` and `temporal-tls` are reserved. Mounts cannot overlap `/tmp`,
`/temporal-tls`, `/bin/maestro`, or `/bin/database-ready`, including parent paths
such as `/bin`. Duplicate volume names, duplicate normalized mount paths, and
mounts referring to unknown volume names fail rendering.
Changes to volumes, mounts, or their Secret references change the migration Job
name. The Temporal Job remains unchanged.

## Readiness

Each Job has one init container that waits for its dependency. Both are
enabled by default with `readiness.enabled: true`.

| Job | Init container | Waits for |
| --- | --- | --- |
| migrate | `wait-postgres` | Maestro authenticates with pgx and `SELECT 1` returns `1` |
| temporal | `wait-temporal` | the Temporal frontend answers (see below) |

`wait-postgres` uses the same `image`, pull policy and `securityContext` as
migration. The NRO image includes the standalone `/bin/database-ready` binary,
built with the application's pgx dependency. Before deploying this chart, confirm
that `/bin/database-ready` accepts `--wait-seconds`, `--interval-seconds` and
`--timeout-seconds`.
A missing binary causes a container start error; an older binary rejects the new flags.
Rebuild the NRO image in either case. The binary reads
`MAESTRO_DB_CONNECTION_STRING` from the same Secret and key as migration, so
`migrations.existingSecret` applies to both. The shared
`migrations.extraVolumes` mounts make TLS files available at the same paths.

The init container runs `/bin/database-ready --wait-seconds N --interval-seconds N
--timeout-seconds N` directly. The command owns the bounded retry loop and uses
`pgx.ParseConfig`, matching `maestro migrate`. Each attempt opens
an authenticated connection and requires `SELECT 1` to return `1`. URI and
keyword connection strings reach pgx unchanged, including runtime parameters
such as `statement_timeout` and pgx client settings. An empty or unparsable
connection string, or a TLS file it names that cannot be read, fails immediately
with a configuration message naming the Secret. A server that rejects the
credentials, database or TLS handshake keeps the Job waiting until its deadline.
Success prints `PostgreSQL authenticated SELECT 1 ready`.

Each attempt is limited to `readiness.attemptTimeoutSeconds` (default `10`),
capped by the remaining readiness deadline. The command bounds connection and
query execution with a context deadline; it does not replace the connection
string's PostgreSQL settings. The probe makes no schema changes.

The connection string stays in the environment and never appears in command
arguments. The command suppresses individual probe errors and reports only readiness status
and the Secret identity on deadline expiry.

`wait-temporal` uses `adminTools.image` and the same address, namespace,
authentication, TLS mounts, and CLI flags as the main script. An API key is
read from `TEMPORAL_API_KEY` and never appears in arguments. It inherits the
chart's security context, like the main container.

* In verify mode it polls `temporal operator namespace describe` until the
  namespace answers.
* In manage mode (`temporal.namespaceManagement.mode: manage`) the namespace
  may not exist yet. It polls `temporal operator cluster health` instead, and
  the main script then creates the namespace.

Every wait is bounded. `readiness.timeoutSeconds` (default `300`) is the
deadline for each init container. `readiness.intervalSeconds` (default `3`) is
the pause between probes. When the deadline passes, the container prints a clear
message to stderr and exits 1. The Job then fails and the pod is not retried
unless `jobs.backoffLimit` allows it. Commands are bounded by the remaining deadline; Temporal commands may need
a short process-group cleanup period after expiration.

The Job's `jobs.activeDeadlineSeconds` (default `600`) still caps the whole
Job, including the init container. Reserve time for the migration itself with
`readiness.migrationHeadroomSeconds` (default `60`). When both the migrate Job
and readiness are enabled, rendering fails unless:

* `timeoutSeconds + migrationHeadroomSeconds < jobs.activeDeadlineSeconds`
* `attemptTimeoutSeconds <= timeoutSeconds`
* `intervalSeconds <= timeoutSeconds`

These constraints reserve time for the migration and let the init container report its
own message before the Job ends with a generic `DeadlineExceeded`. Keep them satisfied
if you change any of these values.

The init containers use fixed small resources (10m CPU, 32Mi memory
requests). They share the chart's `securityContext`: nonroot, read-only root
filesystem, no privilege escalation, and dropped capabilities. A writable
`/tmp` is mounted. The connection string and database driver errors are never printed.

Set `readiness.enabled: false` to remove both init containers. The init
containers are part of the Job spec, so toggling this value or changing
`readiness.timeoutSeconds`, `intervalSeconds` or `attemptTimeoutSeconds` gives the
affected Jobs new names. `readiness.migrationHeadroomSeconds` is checked at render only
and renames no Job.

The Helmfile's presync gates, checks that run before a release is synced, are
optional for this chart. They give earlier feedback and can wait on the operator
or database release; the chart does not depend on them for correctness.

## Temporal prerequisites

By default, `temporal.namespaceManagement.mode: verify` describes the requested
namespace and requires its registered state. `temporal.searchAttributes.mode:
verify` requires these five attributes to have type `Keyword`:

| Attribute | Type |
| --- | --- |
| CreatedBy | Keyword |
| ScriptWorkflowName | Keyword |
| Hostname | Keyword |
| ClusterID | Keyword |
| TenantUUID | Keyword |

`namespaceManagement.mode: manage` creates a missing namespace with
`namespaceManagement.retention` (default `72h`). It proves absence using a
successful JSON namespace list before creation. It never changes an existing
namespace's retention.

This mode needs namespace list, describe, and register permissions, plus cluster health
when readiness is enabled. Verify mode needs describe only. Search-attribute
verification needs list permission; `searchAttributes.mode: manage` also needs create.

Manage mode retries read-only describe and list failures within the configured
bound, including transport failures while the frontend is starting. It also
retries a failed describe when listing shows the namespace already exists.
No creation occurs unless a successful structured list proves absence. After a
creation attempt, even on the last retry, the task runs up to `retry.attempts` further
describes that must confirm the registered namespace. Search-attribute creation gets the
same postcondition budget.

`searchAttributes.mode: manage` creates missing attributes and checks the typed
postcondition. Both search-attribute modes fail on conflicting types. In manage mode,
the task checks all existing attribute types before creating any missing attributes.

A failed creation is accepted only after an authenticated recheck proves the
requested namespace or exact attribute type exists. Failed creation without
that postcondition fails the Job.

The Python task parses Temporal CLI JSON, rejects malformed responses,
and applies `temporal.retry.commandTimeout` to each command and connection.
Retries are bounded by `retry.attempts` and `retry.delaySeconds`. When the namespace
still cannot be described, the Job fails with `Temporal namespace <ns> at <address>
could not be described after <N> attempts (temporal.retry.attempts)`. In `verify` mode,
the message adds that verify never creates the namespace and names `manage` mode. After
a creation attempt, it says that no later describe confirmed the namespace. The
shared Python Temporal module supplies authentication and validation for both
Temporal tasks. The entire
Job is capped by `jobs.activeDeadlineSeconds` (600 by default).
`jobs.backoffLimit` defaults to zero in this chart, preserving an initial failure for
inspection. The Helmfile sets it to 1 (state key `bootstrap.jobs.backoffLimit`), so
under Helmfile a failed pod is retried once before the Job fails.

### Turning the Temporal Job off

`temporal.job.enabled` (default `true`) controls whether the Temporal Job is created.
Disable it for an external Temporal service where a platform team prepares the namespace
and search attributes. This is typical of a shared or hosted service that gives NRO a
namespace without access to the operator APIs the Job calls. Even `verify` mode needs
`temporal operator namespace describe` and `temporal operator search-attribute list`.

```yaml
temporal:
  job:
    enabled: false
```

With the Job off:

* The Temporal Job and its `wait-temporal` init container are not rendered, the same way
  `migrations.enabled: false` removes the migrate Job. The migrate Job and its
  `wait-postgres` init container are unchanged.
* `temporal.address`, `temporal.namespace` and the `temporal.auth` credentials are no
  longer required, and the auth consistency rules do not run, because nothing reads
  them. The schema still checks their types and enums.
* `temporal.namespaceManagement.mode: manage` and `temporal.searchAttributes.mode:
  manage` are rejected, because nothing would create a missing namespace or search
  attribute. Keep both at `verify`, the default.
* Nothing in this release checks Temporal connectivity or authentication. Before NRO
  starts, the platform team must have registered the namespace and created all five
  Keyword search attributes listed above.

Keep the Job on when this chart can reach the frontend and its identity can describe the
namespace and list search attributes. In `verify` mode, the Job catches a missing
namespace or a wrong attribute type before NRO starts.

Under Helmfile the state key `temporal.bootstrapJob` sets this value; see the
[state table](../../docs/configuration/environments.md#state-keys).

## Temporal authentication

The same address, namespace, and authentication mode apply to every CLI request,
including the `wait-temporal` probe. Credentials may differ from NRO
when bootstrap needs administration permissions.

`none` uses plaintext gRPC. API-key mode enables verified server TLS and reads
the key through `TEMPORAL_API_KEY`, never a CLI argument:

```yaml
temporal:
  auth:
    mode: apiKey
    apiKey:
      existingSecret: temporal-bootstrap-key
      key: api-key
```

mTLS mounts an existing Secret read-only and enables hostname verification:

```yaml
temporal:
  auth:
    mode: mtls
    mtls:
      existingSecret: temporal-bootstrap-client
      certKey: tls.crt
      keyKey: tls.key
      caKey: ca.crt       # optional; empty selects the image's system trust roots
      serverName: temporal.example.org # optional TLS SNI/verification override
```

The schema and template validation reject conflicting credential modes while the
Temporal Job is enabled.

The default admin-tools image is published with Temporal CLI 1.6.2. The tasks
follow the JSON and flag contracts of the [namespace operations](https://github.com/temporalio/cli/blob/v1.6.2/internal/temporalcli/commands.operator_namespace.go)
and [search attribute operations](https://github.com/temporalio/cli/blob/v1.6.2/internal/temporalcli/commands.operator_search_attribute.go).
Image overrides must preserve these contracts; `wait-temporal` also requires
`temporal operator cluster health`.

## Images

| Key | Default | Used by |
| --- | --- | --- |
| `image` | None: your NRO build | The migrate Job and `wait-postgres` |
| `adminTools.image` | Public `temporalio/admin-tools`, pinned by digest in `values.yaml` | The Temporal Job and `wait-temporal` |

The default digest identifies the multiarchitecture image published as
`1.29.6-tctl-1.18.4-cli-1.6.2`; both amd64 and arm64 contain Python 3.12.12 at
`/usr/bin/python3`. Overrides must provide Python 3.12 or later and `temporal` on
`PATH`. No pip packages or image build are needed. Newer admin-tools releases can
remove Python; verify the runtime before changing the image.

Set exactly one of `tag` or `digest`. With a digest, clear `tag`. Helmfile uses
`upstreamImages.temporalAdminTools` or the tag in `helmfile/locks/upstream.lock.json`,
shared with the managed Temporal chart. This Helmfile default uses a version tag,
not the standalone chart's digest pin. A digest override is supported with
external Temporal; this stack supports only tagged overrides for managed Temporal. PostgreSQL readiness uses
only the NRO application `image`, whose `/bin/database-ready` must support the
retry flags documented above.

## Mounted Python tasks

`files/nro-python/` is the single source for the native Helmfile tasks and the
Temporal containers. Helm renders these files into an immutable ConfigMap and
mounts them read-only at `/opt/nro-python`. Both Temporal containers run
`python3 -I -B /opt/nro-python <task>`, with `HOME=/tmp`. The interpreter uses the
mounted application directory without loading user site packages or writing bytecode.

The ConfigMap name includes a hash of its filenames and contents. Changing code
therefore changes the Temporal Job's volume reference and name; the migration Job
is unchanged. The ConfigMap is omitted when the Temporal Job is disabled. The ConfigMap
is an ordinary Helm release resource, so upgrades and uninstall manage it alongside the
Jobs. `commonAnnotations` applies to the ConfigMap and the Jobs; no retention policy is
added by default.

## Reconciliation and security

Job names contain a deterministic SHA-256 prefix over the normalized rendered Job
spec plus explicit metadata inputs: labels, annotations, namespace, ServiceAccount
inputs and `runToken`.
Task commands, image references and readiness init containers are part of the spec.
The mounted Python ConfigMap reference is part of the Temporal spec, so script
changes produce a new Job without rebuilding an image.

Image, command, target, Secret references, resources, scheduling, security, and
readiness changes produce new names. There are no timestamps, random values,
secret contents, or circular name hashes.

Completed and failed Jobs have no TTL and remain for reconciliation and
diagnosis. An upgrade can prune old release-owned Jobs when their names change.

Unchanged input leaves a completed Job inert. To retry after changing a Secret's
contents behind an unchanged name, or to deliberately rerun
migration/verification, change `runToken`. Secret reference changes produce new
Jobs automatically.

By default, uninstalling this chart deletes its Jobs, Python ConfigMap and ServiceAccount. It does
not delete external Secrets, databases, namespaces, or search attributes.

Both Jobs default to a nonroot UID/GID, `RuntimeDefault` seccomp, dropped Linux
capabilities, no privilege escalation, and a read-only root filesystem with a
writable `/tmp`. Test image overrides against these settings.

Kubernetes placement and security maps and `resources` are configurable.
`imagePullSecrets` applies to both Jobs and all their init containers. Existing
ServiceAccounts are supported via `serviceAccount.create: false` with an
explicit name. No Kubernetes permissions are granted by this chart.

NetworkPolicies installed elsewhere must allow DNS and each Job's
PostgreSQL and Temporal connections, including those of the init containers.

## Offline checks

Run the suite from the Helm module root:

```sh
# Run the bootstrap chart's test suite.
bazel test //:remediation_orchestrator_bootstrap_chart_test
```

To check by hand, run from the Helm module root with Helm 3.19.4 or later
([Requirements](#requirements)). Render with the same values as well as linting:
`helm template` evaluates every template check, so use its exit status for fail-closed
validation.

```sh
# Lint the chart with the test values.
helm lint --strict ./charts/remediation-orchestrator-bootstrap \
  -f ./charts/remediation-orchestrator-bootstrap/ci/lint-values.yaml
# Render the chart to validate the test values.
helm template nro-bootstrap ./charts/remediation-orchestrator-bootstrap \
  -f ./charts/remediation-orchestrator-bootstrap/ci/lint-values.yaml
```

The tests check positive and
negative renders, Secret and auth shapes, complete spec hash changes, and
ordinary Job ownership. They also run `helm lint --strict`, package the chart
(`.helmignore` keeps `tests/` and `ci/` out) and check that the longest release name
still gives Job names of at most 63 characters.

They run Python tasks against controlled fakes. Stateful Temporal cases cover
credentials, creation races, typed postconditions, malformed JSON, retry bounds and
idempotence. PostgreSQL command wiring is checked here; the application's Go tests in
`internal/postgresready` and `cmd/database-ready` cover
unchanged DSNs, authenticated results, retries, deadlines and secret-free diagnostics. Gate tests verify password transport over stdin without a shell.

The tests do not replace live database migrations or live API-key and mTLS
handshakes against your services. `bazel test //...` runs this suite together with
every other offline check.
