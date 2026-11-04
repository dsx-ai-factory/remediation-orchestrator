# NVIDIA Remediation Orchestrator Helm deployment: design

This document explains how the NVIDIA Remediation Orchestrator (NRO) Helm deployment
is structured and why. For usage, start with the [Helm overview](README.md). The
[glossary](docs/reference/stack.md#glossary) defines the terms used here, and the
[quick starts](README.md#install-the-stack) walk through installation step by step.

## Goals and non-goals

Goals:

- After the local prerequisites and image loading, one Helmfile `sync` installs a working
  stack on a fresh kind cluster, with no state file
  ([Quick start: Local K8s](docs/quick-start/local-k8s.md)).
- The same Helmfile installs the stack on a shared cluster from one state file.
- Each step waits for its dependencies and fails with a clear message, not a hang.
- Infrastructure comes from maintained upstream charts at pinned versions; the Bazel
  tests verify their archives against recorded checksums
  ([Version pinning](#version-pinning)).
- The two local charts are usable with plain Helm, without Helmfile.
- No credentials in values or state; everything sensitive is a Kubernetes Secret.

Out of scope:

- A production profile: high availability, backups, TLS between components and
  credential rotation are left to the operator.
- Installing an identity provider or proxy. `dev` uses an existing Dex, an
  authenticating proxy or Teleport.
- Publishing a container image. Users build the image from an application source
  checkout ([image build instructions](../docs/docs/deployment/images.md#build-the-nro-image)).
- Deploying workflow scripts. The charts load none; scripts reach a tenant through the
  script bundle API.

## Architecture

At runtime, NRO uses PostgreSQL for application data and Temporal to coordinate
workflows. In the default managed stack, Temporal uses a separate PostgreSQL cluster for
workflow history and visibility data. The collector receives NRO's metrics and traces;
bootstrap prepares the NRO database schema and Temporal prerequisites before Helmfile
installs or upgrades NRO.

This example shows managed PostgreSQL, Temporal and telemetry with `cnpg.install: true`,
as used by the local quick start. Boxes group releases by chart source; arrows show
Helmfile `needs`, pointing from a prerequisite to the release that waits for it. They do
not show runtime traffic, installation stages or namespace boundaries.

```mermaid
flowchart TB
    accTitle: Helmfile release dependencies with managed backing services
    accDescr: Upstream charts provide the CNPG operator, two PostgreSQL clusters, Temporal and the collector. The operator precedes both database releases. Temporal waits for its database. Bootstrap waits for the NRO database and Temporal. NRO waits for bootstrap and the collector. Groups identify chart sources, not installation stages or namespaces.

    subgraph upstream["Upstream charts"]
        operator["cnpg"]
        database["nro-db"]
        temporalDatabase["nro-temporal-db"]
        temporal["nro-temporal"]
        collector["nro-collector"]
    end

    subgraph local["Local charts"]
        bootstrap["nro-bootstrap"]
        nro["remediation-orchestrator"]
    end

    operator --> database
    operator --> temporalDatabase
    temporalDatabase --> temporal
    database --> bootstrap
    temporal --> bootstrap
    bootstrap --> nro
    collector --> nro
```

The collector has no prerequisites, so Helmfile can install it in parallel with the
other releases.

With `cnpg.install: false`, the operator release and its arrows are absent; managed
databases still verify the existing operator before installation. External backing
services have no releases in this graph. The bootstrap release remains responsible for
database migrations; disabling the optional Temporal bootstrap Job does not remove that
release. See [Components](docs/reference/stack.md#components) for release-to-chart names,
[Dependency and wiring](docs/reference/stack.md#dependency-and-wiring) for endpoints and Secret
references, [Backing service modes](#backing-service-modes) for external services and
[Version pinning](#version-pinning) for chart versions. Run Helmfile's `show-dag` with
your environment and state file to inspect your graph.

All releases except the CloudNativePG operator share one namespace. The NRO chart and
the bootstrap chart receive Secret names and service addresses, never credentials; the
Helmfile derives them from fixed release names, or from state for an external service.

## Two local charts, upstream infrastructure

The two charts maintained in this Helm module cover the NRO-specific resources. They
support both local and shared installations directly:

- `remediation-orchestrator` runs the server. It consumes an existing database
  Secret, a Temporal address and optional Dex and telemetry endpoints. The chart
  generates no credentials and has no install or upgrade hooks; its only hook is the
  `helm test` Pod. It therefore works equally with the managed databases here or with
  external PostgreSQL and Temporal. Schema migrations belong to the bootstrap chart
  unless `database.migrateOnStartup` is true. That option is available with plain Helm
  and rejected by the Helmfile; see
  [Database migrations](charts/remediation-orchestrator/README.md#database-migrations).
- `remediation-orchestrator-bootstrap` owns the one-time and per-upgrade work:
  the schema migration and Temporal namespace and search attributes. Keeping it
  separate gives migrations their own lifecycle and failure surface, apart from
  NRO rollouts.

PostgreSQL, Temporal and the collector come from their upstream charts rather than
charts we would wrap and maintain. Upstream charts track their projects' releases,
security fixes and documentation. The cost is that we adapt to upstream values
schemas: each release has a small mapping template in `helmfile/values/`, and an
upstream version bump means reviewing that mapping.

## Bootstrap chart

The bootstrap chart runs up to two ordinary Kubernetes Jobs, not Helm hooks:

| Job | Waits with | Main work |
| --- | --- | --- |
| `<fullname>-migrate-<hash>` | `wait-postgres` init container: authenticated pgx `SELECT 1` through the NRO image | `/bin/maestro migrate` with the NRO image |
| `<fullname>-temporal-<hash>` | none; the script retries every Temporal command | an inline POSIX `sh` script in the admin-tools image creates or verifies the namespace and five Keyword search attributes |

The Helmfile sets the chart's fullname to the release name.

Design choices:

- **Ordinary Jobs, named by a content hash.** Each Job name includes a SHA-256 prefix
  computed over the normalized Job spec (image, command, Secret references, scripts,
  readiness deadlines and intervals) and `runToken`. A changed spec produces a new Job,
  which also sidesteps the immutability of a Job's pod template. An unchanged spec
  leaves the completed Job in place, so a repeated `sync` does not rerun it. Jobs are
  visible release resources: Helm `waitForJobs` blocks dependents until they complete,
  and a failed Job stays for inspection (no TTL). Helm hooks would hide these Jobs from
  the release, complicate retries and interact poorly with rollback.
- **`runToken` reruns on demand.** Changing it renames both Jobs, for example
  after a Secret's contents change behind an unchanged name.
- **Bounded readiness.** By default, the migrate Job starts with a readiness init
  container (`readiness.enabled: true`), and the Temporal Job retries its commands
  within the same deadline. That deadline is the chart value
  `readiness.timeoutSeconds`, which Helmfile sets from the state key
  `bootstrap.readiness.timeoutSeconds` (300 s). When it expires, the container exits 1
  with a clear message. The chart refuses to render unless the deadline plus the
  migration headroom, and the deadline plus the Temporal command timeout, stay below
  the Job's `activeDeadlineSeconds` (600 s). The readiness message therefore appears
  before a generic `DeadlineExceeded`. These dependency checks also run when the chart
  is installed without Helmfile.
- **`verify` and `manage` modes.** The chart defaults to `verify`: it only checks
  that the Temporal namespace and attributes exist with the right types, which
  suits a shared Temporal service. Helmfile sets `manage` for the managed server
  because it owns that server, and passes `temporal.management` (default `verify`)
  for an external one. In `manage` the Job creates what is missing and never changes
  an existing namespace. Conflicting attribute types fail in both modes. Rerunning is
  idempotent.
- **Shell in the server's own admin-tools image.** The Temporal script needs only a
  POSIX shell, a few base utilities and the Temporal CLI
  ([image contract](charts/remediation-orchestrator-bootstrap/README.md#images)), so it
  runs in the admin-tools image from the same Temporal release as the server, which has
  no Python. Helm passes the script inline, so editing it renames the Job without a
  ConfigMap or image build.

## Readiness gating

Five layers order the sync:

| Layer | Where | What it checks |
| --- | --- | --- |
| Helm `wait` and `waitForJobs` | `helmDefaults`, timeout from the state key `readiness.timeoutSeconds` (900 s) | Each release's workloads are ready and its Jobs complete before dependents start. |
| `wait-for-cnpg-operator` in `scripts/nro_helm/gates.py` | presync hook on each database release | The five CNPG CRDs are Established, the operator Deployment has rolled out and runs exactly `cnpg.expectedImage`, and the webhook has an endpoint and injected CA bundles. |
| `wait-for-postgresql` in `scripts/nro_helm/gates.py` | presync hook on `nro-temporal` (Temporal database) and `nro-bootstrap` (NRO database) | The CNPG Cluster is Ready, its Secret has `uri`, `username` and `password` with the expected owner, and an authenticated `SELECT 1` succeeds on each database from the primary pod. |
| Temporal schema hook | The `temporal/temporal` chart's schema Job, a `pre-install,pre-upgrade` hook of `nro-temporal` | Both Temporal stores are set up and updated before Helm creates or updates any Temporal server; a failed hook fails `nro-temporal` and stops the releases that need it ([details](docs/configuration/services.md#temporal-schema-migration)). |
| Bootstrap readiness | the migrate Job's init container and the Temporal Job's retries, in every mode; plain Helm can disable the init container with the bootstrap chart value `readiness.enabled: false` | Authenticated PostgreSQL access; a reachable Temporal frontend. |

The presync gates use the same Kubernetes context as Helmfile
([Environments](docs/configuration/environments.md#environments)) and inherit
`KUBECONFIG`. Native Helmfile's `--kubeconfig` reaches Helm only, so select the
kubeconfig through `KUBECONFIG`
([Select the cluster](docs/configuration/environments.md#select-the-cluster)). Unlike
the schema hook, which writes the Temporal schema, the presync gates are read-only apart
from the `kubectl exec` query. They pass the password on stdin rather than in arguments
and are bounded by the same deadline.

The gates fail earlier and more clearly than the bootstrap Jobs, and they check the
operator, which no chart can see. The Jobs' own waits keep the charts correct without
Helmfile. The Helmfile's own event hooks are presync only, and it declares no global
hook; `tests/readiness_gates.py` fails if a postsync or global hook appears. The schema
hook is a Helm resource hook, not a Helmfile event hook.

### Release graph

With every service managed, the graph is `nro-temporal-db -> nro-temporal ->
nro-bootstrap -> remediation-orchestrator`, with `nro-db` before `nro-bootstrap` and
`nro-collector` before the NRO release. An external service's releases and their needs
drop out.

| Decision | Why |
| --- | --- |
| The Temporal schema runs as the upstream chart's own `pre-install,pre-upgrade` hook of `nro-temporal` | The chart orders it before the servers and carries its own schema handling across chart upgrades, so the stack needs no separate release for it ([schema migration](docs/configuration/services.md#temporal-schema-migration)) |
| Concurrent first starts may race to create the cluster metadata | A restarted loser reads the winner's record. Serializing the first start would need another release or Pod, so a few restarts after the first install are the accepted cost. The bootstrap Temporal Job retries its commands while the frontend restarts |
| The Temporal ServiceAccount is the chart's own hook account | A stack-owned account would need a copy of the account and a second hook account for the schema Job; a stable UID does not justify that ([the account](docs/configuration/services.md#the-temporal-serviceaccount)) |
| No `helm.sh/*` or `meta.helm.sh/*` key in `temporal.values` | Chart 1.7.0 writes `schema.jobAnnotations` after its own hook annotations, so an operator key could move the schema Job after the servers or change its deletion and ownership |
| `nro-bootstrap` stays one release | Its two Jobs are independent, so another release would add no ordering guarantee |
| `apply` is supported; `sync` recovers a failed release | helm-diff compares against the latest stored revision, including a failed one ([diff and apply](docs/operations/maintenance.md#optional-diff-and-apply)) |

## Environments and state

Environment selection and state merging decide which settings Helmfile validates and
deploys. Environments and state describes the
[state layers](docs/configuration/environments.md#state-layers) and the differences
between [environments](docs/configuration/environments.md#environments). The table
below records why these rules exist.

| Decision | Why |
| --- | --- |
| `local` pins `kubeContext: kind-remediation-orchestrator` ([overrides](docs/configuration/environments.md#environments)) | `local` installs an unauthenticated NRO and a cluster-wide operator, so it must not follow a shared current kubectl context |
| Passthroughs cannot set the keys the stack wires; setting one fails and names the owning state key. [Tune the charts through passthroughs](docs/configuration/environments.md#tune-the-charts-through-passthroughs) lists them | The state checks always see those keys, and NRO and the migration Job share one image. NRO cannot point at a database or Temporal namespace other than the one bootstrap prepared. NRO also cannot turn on startup migrations (`database.migrateOnStartup`), so the bootstrap Job stays the only migrator |
| Each managed upstream chart has its own passthrough (`cnpg.values`, `postgresql.values`, `temporal.values`, `telemetry.values`), merged last, after the stack's values | Operators can tune backups, resources and exporters without forking `helmfile/values/`; the keys the stack wires stay protected |
| Boolean state keys must be real booleans | Template truthiness would read the string `"false"` as true and, for `cnpg.install`, install an operator |
| Under `-e dev`, a state string that contains `REPLACE_ME` is rejected | A copied example fails before anything renders, on every Helmfile command, instead of at a presync gate or pod scheduling |
| The core state is checked against a JSON Schema, `helmfile/state.schema.json`, that closes every map except `auth`, `config` and the passthroughs, whose keys the charts own | Without the schema, a misspelt key would silently leave the defaults in force, and a value of the wrong type would stop a template with a raw error. Helmfile calls a Python launcher that runs Helm's schema validator. Native Helmfile therefore needs Python 3.12 or later alongside Helm and Helmfile, with no host pip packages |

The Helmfile validates state before it renders any release and fails closed with a
message that names the key and the fix. Namespaces come only from state, so a native
`--namespace` override fails. Rules that depend only on chart values stay in the
charts, so they also hold under plain Helm. Those rules report on `template`, `diff` and
`sync`, but not on `build`. The Dex, Teleport and administrator-group rules are among
them: state supplies only a default `auth.mode` and passes the whole `auth` map to the
NRO chart. The release, protected-path and image checks of the managed-chart
passthroughs run once while the state renders, so `build` and `list` report them too.

## Backing service modes

Operators who already run PostgreSQL and Temporal, including teams moving an existing
deployment onto this stack, must keep their data stores and workflow history. Each
service has a mode key that chooses between the managed release and an external
service.
[Use existing backing services](docs/configuration/services.md#use-existing-backing-services)
describes the keys and their usage.

| Decision | Why |
| --- | --- |
| Modes are declared in state | Rendering must stay deterministic, and it cannot probe a cluster for existing services |
| An external service's releases are omitted, never declared with `installed: false` | `installed: false` makes `sync` uninstall the release, so flipping a mode would delete a cluster that holds data. Removing a previously managed store stays a deliberate `helm uninstall` after a backup |
| Presync gates run only for managed databases | The gates check CNPG objects by name, which an external database may not have. The enabled bootstrap Jobs still wait for connectivity in every mode |
| External Temporal follows `temporal.management`, default `verify` | A shared server may forbid namespace registration; the managed server is ours, so it always uses `manage` |
| `temporal.bootstrapJob: false` skips the bootstrap Temporal Job, for externally prepared Temporal in `verify` mode only ([how](docs/configuration/services.md#skip-the-bootstrap-temporal-job)) | A platform team may prepare the namespace and search attributes on a server that gives bootstrap no admin access. The managed server starts empty, and `manage` needs the Job to create what is missing, so skipping the Job is rejected in both cases. The bootstrap chart drops its Temporal requirements along with the Job, so plain Helm gets the same switch. Database migration is unaffected |
| Keys of the other mode are rejected, as is `temporal.web` with external Temporal | A half-finished switch fails before anything renders, on every Helmfile command, instead of being silently ignored |
| `database.connectionStringKey` must be `uri` for the managed database; external endpoints and addresses must be `host:port` strings | CNPG only provides `uri`, and a wrong key or a non-string endpoint would render a pod that cannot start or an NRO that exports to localhost |
| `bootstrap.migrations.extraVolumes` and `extraVolumeMounts` are state keys | An external database with a private CA needs the bundle in the migration Job and its init container, not only in NRO; the NRO side already has the passthrough |

## Version pinning

`helmfile/locks/upstream.lock.json` records each upstream chart's repository,
version and archive sha256, the images the stack uses, and the tested Helm and
Helmfile versions. `//bazel/tests:lock_tools_test` keeps those tool versions equal to
the binaries Bazel pins. The Helmfile reads release chart versions from the lock, and
the Temporal and collector value templates read their image tags from it. A Temporal
chart bump also needs a review of the values mapping in `helmfile/values/temporal.yaml.gotmpl`
and the protected paths
([procedure](VALIDATION.md#upstream-charts-and-evidence)). The CNPG operator and
PostgreSQL images are state keys
(`cnpg.expectedImage`, `postgresql.image`), so a state file can override them;
`tests/validate.py` checks that their defaults equal the lock.

The Bazel tests verify downloaded chart archives against the lock's sha256 values and
check that every repository the Helmfile declares is https and is the one the lock pins
([Validation](VALIDATION.md)). Native Helmfile pins chart versions but does not compare
downloaded archives against this custom checksum lock.

## Bazel module

The `helm/` directory is the Bazel module `nro_helm`; [BAZEL.md](BAZEL.md) shows how to use it.

| Decision | Why |
| --- | --- |
| Native Helmfile is the operator interface; Bazel supplies tests and pinned tools | Operators deploy without Bazel using the versions in the [support matrix](docs/reference/tools.md#support-matrix). Bazel pins the versions used for regression tests |
| The tools sit in a rules_multitool hub of their own, `nro_helm_tools` | For one hub, rules_multitool merges every module's lockfile without a conflict check, applying the root module last. A shared hub would therefore let a consuming module silently replace these pins |
| A module extension downloads the upstream chart archives named in `helmfile/locks/upstream.lock.json` | Tests render offline, and Bazel refuses an archive whose sha256 differs from the lock |

## Security posture

- State holds no credentials. Database credentials are generated by CNPG; the Dex
  client secret is a Secret you create. Charts receive Secret names and keys only.
- By default, NRO and the bootstrap Jobs run non-root (UID 10001) with a read-only root
  filesystem, dropped capabilities, `RuntimeDefault` seccomp and no service-account
  token. The optional Temporal UI nginx proxy runs as UID 101 instead, and the
  `helm test` Pod as UID 65532. `kubernetesAccess.enabled` deliberately mounts the
  NRO token for module RBAC. The security contexts accept further fields within the
  chart's checks
  ([Operational notes](charts/remediation-orchestrator/README.md#operational-notes)).
  Upstream charts keep their own security settings.
- Authorization is on by default with authentication: every mode except developmentNone
  enables RBAC and requires non-empty `siteAdminGroups`. Deploying without
  administrators requires an explicit opt-in, which the chart prints at install
  ([Authorization](charts/remediation-orchestrator/README.md#authorization)).
- In nvproxy, oidcProxy and teleport modes, the identity layer in front of NRO
  authenticates users. In teleport mode, NRO verifies a JWT that only the Teleport agent
  is meant to present. In nvproxy and oidcProxy modes, NRO also verifies the forwarded
  token against `auth.trustedJwtIssuers`. The NRO chart requires an enabled NetworkPolicy with restricted
  peers and a ClusterIP Service. It rejects Ingress and requires REPL sessions to refuse
  requests without an identity
  ([the proxy modes](charts/remediation-orchestrator/README.md#the-proxy-modes)).

  Operators must verify the effective network and proxy policy. The chart cannot prove
  that only the identity layer matches the selected peers or that the cluster enforces
  NetworkPolicy. It also cannot verify what the proxy's own policy allows.
- Unauthenticated mode is accepted by the Helmfile only in `local`. The standalone
  chart requires the explicit acknowledgement `development.allowUnauthenticated: true`
  and refuses Ingress, HTTPRoute, external Service types and the Temporal UI proxy in
  that mode.
- The database gate needs `pods/exec` in the target namespace.

## Known limits

Validation is described in [VALIDATION.md](VALIDATION.md); its
[Limits](VALIDATION.md#limits) section lists what cluster-free checks cannot prove.

| Area | Today | Operator responsibility |
| --- | --- | --- |
| Image | this guide supplies no published image | build or supply a compatible image ([Build the NRO image](../docs/docs/deployment/images.md#build-the-nro-image)) |
| Migrations | forward only; Helm rollback cannot undo them | back up before upgrades ([Upgrade](docs/operations/maintenance.md#upgrade)) |
| Availability | one PostgreSQL instance and one Temporal replica by default; NRO uses the `Recreate` deployment strategy | test replicas and rollout strategy for your modules ([Operational notes](charts/remediation-orchestrator/README.md#operational-notes)) |
| Backups | disabled by default on both managed CNPG clusters | configure them through `postgresql.values` ([passthroughs](docs/configuration/environments.md#tune-the-charts-through-passthroughs)) |
| TLS | managed Temporal and collector traffic is plaintext; managed Temporal auth `none`; external Temporal accepts `apiKey` or `mtls` | use external services where transport security is required ([Use existing backing services](docs/configuration/services.md#use-existing-backing-services)) |
| Telemetry | the managed collector logs to the debug exporter by default | add an exporter through `telemetry.values`, or send to an external collector |
| Proxy trust | the proxy modes rely on the cluster enforcing NetworkPolicy; without it any pod can reach port 6787 | check that peers cover only the identity layer ([Security posture](#security-posture)) |
