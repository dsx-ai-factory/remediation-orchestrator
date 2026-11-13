---
name: nro-helm
description: Modify, review, or debug the NVIDIA Remediation Orchestrator Helm stack. Use for this checkout's charts, state mappings, and release graph.
---

# NRO Helm

- Work with the Helm module directory containing this skill; the links below are relative
  to this file, so they resolve inside that checkout.
- Run native commands from the Helm module root, the directory holding
  `helmfile/helmfile.yaml.gotmpl`, as `helmfile -f ./helmfile <args>`.
- Pass `--state-values-file` a quoted absolute path and never save operator YAML directly
  in `helmfile/`
  ([where state files live](../../docs/configuration/environments.md#where-to-keep-your-state-file)).
- Use Python 3.12 or later as `python3` on the host, Helm 3.19.4 or later (including
  Helm 4) and Helmfile 1.8.1; the
  [support matrix](../../docs/reference/tools.md#support-matrix) gives CI coverage and the
  [prerequisites](../../docs/reference/tools.md#prerequisites) installation.
- The bootstrap Temporal Job runs an inline `sh` script, not Python; admin-tools image
  overrides must keep the
  [bootstrap image contract](../../charts/remediation-orchestrator-bootstrap/README.md#images).

## Authority

- Use the checkout's instructions and the user's deployment and publication permissions.
- Editing or previewing does not authorize `sync`, `apply`, `destroy`, live Helm tests,
  or publication. Run live checks only within the user's authorized scope.

## Choose the layer

| Task | Start with |
| --- | --- |
| Orientation, terms, state keys | [Helm overview](../../README.md), the [stack reference](../../docs/reference/stack.md) with its glossary, and [Environments and state](../../docs/configuration/environments.md) with its state keys and layers |
| Installation, operations and debugging | The [Local K8s](../../docs/quick-start/local-k8s.md) and [Shared K8s](../../docs/quick-start/shared-k8s.md) quick starts, [Update and remove deployments](../../docs/operations/maintenance.md) and [Troubleshooting](../../docs/operations/troubleshooting.md) with its validation messages |
| Release ordering and design decisions | [Design](../../DESIGN.md) and [the Helmfile](../../helmfile/helmfile.yaml.gotmpl) |
| Stack wiring | [State defaults](../../helmfile/environments/defaults.yaml) and `helmfile/values/*.gotmpl` |
| Independently installable chart behavior | The [NRO chart](../../charts/remediation-orchestrator/README.md) or [bootstrap chart](../../charts/remediation-orchestrator-bootstrap/README.md); keep their plain-Helm contract distinct from Helmfile state validation |
| Tool pins or use from another module | [Bazel guide](../../BAZEL.md) |
| Tests | [Validation guide](../../VALIDATION.md) and its [faster subsets](../../VALIDATION.md#faster-subsets-while-iterating) |

## Invariants to preserve

- Keep the `remediation-orchestrator` release, chart, namespace and image names, the
  `nro-` prefix for supporting releases, and `maestro`/`MAESTRO_*` in the runtime. Trace
  derived Secret names, selectors and endpoints when changing wiring.
- Readiness gates are Helmfile `presync` hooks only; do not add `postsync` readiness or
  a global Helmfile hook. The graph is `nro-temporal-db -> nro-temporal -> nro-bootstrap
  -> remediation-orchestrator`. With managed Temporal, the pinned chart's schema Job is a
  `pre-install,pre-upgrade` hook of `nro-temporal`, so both stores are migrated before the
  servers; keep `schema.useHelmHooks` protected, and reject any
  `helm.sh/*` or `meta.helm.sh/*` key in `temporal.values`
  ([migration](../../docs/configuration/services.md#temporal-schema-migration)).
- `temporal.values.serviceAccount` passes through to the chart: with `create: true` the
  account is the chart's own `pre-install, pre-upgrade` hook, recreated on every upgrade
  and used by the servers and the schema hook. Do not add stack-side ownership for it
  ([the account](../../docs/configuration/services.md#the-temporal-serviceaccount)).
- Keep chart-value constraints in the charts so plain Helm enforces them.
  Core state checks run before release selection, including on `build` and `list`.
  Checks requiring live cluster state, such as Secret contents or connectivity,
  belong in presync gates or bootstrap containers. Do not add `lookup` or live
  probes that make rendering depend on a cluster; downloading chart dependencies
  is a separate concern.
- Omit an external backing service's releases; never declare them `installed: false`,
  so a mode switch cannot delete data.
- Passthroughs cannot set the keys the stack wires from top-level state, for NRO or for
  the upstream charts ([the list](../../docs/configuration/environments.md#tune-the-charts-through-passthroughs)).
  Use the same top-level image reference for the NRO deployment and bootstrap
  migration Job. `remediation-orchestrator.database.migrateOnStartup` stays rejected,
  so bootstrap is the only migrator under Helmfile. Preserve the NRO chart's
  `database.migrateOnStartup` option for plain-Helm deployments and, when it is `true`,
  set `migrations.enabled: false` in any bootstrap chart deployed alongside.
- External backing-service modes still keep the bootstrap database migration Job;
  they change provisioning and managed-service gates, not migration ownership.
  `temporal.bootstrapJob: false` is allowed only for external Temporal in `verify`
  mode and skips only the Temporal prerequisite Job.
- `-e local` pins `kubeContext: kind-remediation-orchestrator`; only `--kube-context` or
  `HELMFILE_KUBE_CONTEXT` override it. Readiness hooks inherit `KUBECONFIG`; native
  `--kubeconfig` reaches Helm only.
- The NRO chart's `extensions.configToml` fragments stay literal (no `tpl`), write only `[modules.<module>]`
  tables, fail on conflict instead of replacing, and need chart-managed `config.toml`.
- Keep the chart's collision checks for env, ports, volumes and normalized mount paths,
  and the allow list of extension volume types.

## Validate

Start with the Bazel target for the changed part, then finish shared stack changes with
`bazel test //...` ([faster subsets](../../VALIDATION.md#faster-subsets-while-iterating)).
Preview without a cluster:

```sh
helmfile -f ./helmfile -e dev \
  --state-values-file "$HOME/.config/remediation-orchestrator/dev.yaml" \
  -l component=remediation-orchestrator template
```

Native operations pin chart versions but do not verify the custom archive sha256
entries. `diff` and `apply` require a separately verified helm-diff plugin compatible
with the selected Helm version; recover a failed release with `sync`, not `apply`
([diff and apply](../../docs/operations/maintenance.md#optional-diff-and-apply)). Use `build` to
inspect release `needs`; a selected `sync` skips unselected needs, such as `nro-temporal-db`
before a selected `nro-temporal`, unless given `--include-needs` (direct needs) or
`--include-transitive-needs` (all prerequisites). Pass exact
`group/version/Kind` capabilities for optional CRDs. Cluster-free rendering does not
prove image pulls, TLS handshakes, route acceptance or module connectivity; report the
checks actually run and the runtime evidence still missing.
