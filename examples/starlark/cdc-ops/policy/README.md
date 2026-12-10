# Policy rules of the cdc-ops script bundle

The rules the agent module consults about the mutating tools of the programs in this script bundle
(`../README.md`). They are a full rule set in the Rego package `maestro.cdc`. They are not compiled into
Maestro: a deployment that runs the programs loads this directory in place of the agent module's default
rules (`agentpolicy/README.md`, "Loading a full rule set from a directory").

| File | What |
|---|---|
| `cdc.rego` | package `maestro.cdc`: the rules. Configuration gates (tenant → tools → environments, approver groups, business hours on production, repair armed, the DDL allowlist) are decided from `data.cdc`; the state gates (a stopped-run record before a repair, a lost or unattended slot before a drop) are enforced by the lakehouse module inside the functions the tools call, because the input carries no live pipeline state. The decision is `data.maestro.cdc.decision` |
| `cdc_test.rego` | the rules' tests, with their own fixture; the four `example_data` tests leave the fixture out and run `data.json` |
| `data.json` | an example data document in the form the engine loads: the whole object is OPA's `data`, so the rules' part sits under `cdc` (one test rig and one example environment, two tenants, the DDL allowlist) |
| `policy_test.go`, `BUILD.bazel` | the Go test that runs the rule tests in CI and loads this directory through the policy engine |

## Loading the rules

In the agent module's block of the configuration file:

```toml
[modules.agent]
require_approval = true
approval_timeout = "30m"
policy_first = true
policy_rules_dir = "<checkout>/examples/starlark/cdc-ops/policy"
policy_query = "data.maestro.cdc.decision"
policy_data_file = "<checkout>/examples/starlark/cdc-ops/policy/data.json"
policy_timeout = "5s"
```

- `policy_rules_dir` names a directory with `cdc.rego`. The engine reads the `.rego` files directly in the
  directory and skips `*_test.rego`, dot-files, every other file and every subfolder, so this folder can be
  named as it is. A deployment usually mounts a copy of `cdc.rego` instead (on Kubernetes, for example, a
  ConfigMap mounted into the Maestro container).
- The directory replaces the default rules as a whole. The default rules' permissions and their `agent` keys
  in the data document do not apply; remembered approvals are matched by the rules here (see "Asked first, and
  remembered approvals").
- A deployment that needs one more rule adds it as a second file in package `maestro.cdc` beside its copy of
  `cdc.rego`. The facts that differ between deployments belong in the data document, not in a rule.
- `policy_query` names the decision, because the rules decide in their own package.
- `policy_data_file` is the deployment's own document: its tenants, environments, approver groups and
  allowlist. `data.json` is a complete example and fits a test rig as it is. The file is read at every
  decision, so a replaced file is in effect at the next one.
- `approval_timeout` must be set: rule 1 refuses an approval that has no expiry, and the expiry comes from
  this setting. The agent module does not check that the setting is there.
- `policy_first` asks the rules before any person. Without it the rules are asked only after an approval,
  and no approval is remembered.

The input contract is the agent module's: `modules/agent/policy.go` builds the input and reads the answer.
The rules read `tenant`, `tool`, `code_hash`, `now`, `params` (the flat view of the tool's parameters),
`approval` (`approver`, `code_hash`, `expires_at`) and, when they are asked first, `workflow`, `run_scope`
(`workflow_id`, `run_id`) and `grants`. A tool's function name is the policy's tool name, and the
environment is the tool parameter `env`.

## What the rules decide

| Rule | A call is refused when |
|---|---|
| 1 | there is no approval; the approval's code hash is not the call's; it has no expiry or has expired; the approver is not in the list (the environment's `approvers` when the entry has one, the tenant's otherwise) |
| 7 | the tenant is not enrolled, the tool is not in the tenant's `tools`, the environment is unknown or not in the tenant's `envs` |
| 2 | `start_bootstrap` on a production environment: the approver is not in the environment's own group, or the time is outside the environment's `business_hours` |
| 3, 3b | `start_repair` where `repair_armed` is not true; or the run's facts hold no repairable record (`stopped_run_present`, `repair_pending`) |
| 4, 4b, 4c, 4d | a slot drop on a production environment (`drop_slot_remnant`, `stop_pipeline`): the approver is not in the environment's own group. No business-hours limit, because a dead slot retains WAL on the source until it is dropped. And `drop_slot_remnant` whose facts show neither `wal_status = lost` nor `manager_running = false`. And either tool when the facts say the run can continue (`run_can_continue = true`: no manager, a manifest that is not a pending repair, its slot present with its WAL not lost): such a run is resumed, never torn down. And `stop_pipeline` whose facts show neither `manager_running = false` nor `stream_blocked = source_truncate`: a pipeline whose manager runs is torn down only when a TRUNCATE on a published table blocks its stream, the one fault a re-seed alone gets past |
| 5 | `ensure_raw_table` on another schema than the environment's `schema`, with an operation outside `ddl_allowlist`, or on an environment entry that has no `schema` |
| 6 | `restart_pods` without `secret_refresh_confirmed = true` in the facts, or while a repair begin step runs |
| 9 | `resume_pipeline` whose facts do not say `run_can_continue = true`. No production gate beyond rule 1 and no business hours: a resume truncates nothing and drops nothing |
| 8 | (an exemption, not a refusal) an environment with `allow_all = true`, the test rig, skips rules 2, 3, 4 and the refresh half of 6; rule 1, the state halves (3b, 4b, 4c, 4d, 9) and rule 5 still hold |

A key a rule needs and does not find never reads as permission: an environment entry without `production` is
treated as production, one without `repair_armed` as not armed, one without `schema` refuses DDL, and a
`restart_pods` call without the refresh fact is refused. The rules decide from configuration and from the
facts the run read before it started; live state (is the slot really unattended, does a stopped-run record
exist) is the lakehouse module's own check inside the function the tool calls, and that check fails closed too.

Policy data of the wrong shape is refused in the same way: `tenants` or `envs` that is not an object, a tenant or
environment entry that is not an object, an input without a tenant, an approval without an approver, and an
`operations` value that is not a list each refuse the call instead of leaving the rules without a say.

## The data document

What the file holds: `{"cdc": {"tenants": {...}, "envs": {...}, "ddl_allowlist": [...]}}`, every field named
in `cdc.rego`; `data.json` is a complete example. The tenants are keyed by the tenant's id, which is `default`
on a single-tenant Maestro. A file that cannot be read or is not a JSON object does not stop Maestro: every
decision is an error, so every marked call is refused until the file is fixed. An empty object is a valid
document that refuses everything with "policy data missing": an absent `cdc` document never reads as "nothing
forbids" (rules at the top of `cdc.rego`, pinned by three tests).

What-if before a change, with the OPA binary or image (the same engine version as `go.mod` pins), from the
repository root:

```bash
opa eval -d examples/starlark/cdc-ops/policy/cdc.rego -d <the data document> -i input.json 'data.maestro.cdc.decision'
```

## Asked first, and remembered approvals

The agent module can ask the policy before any person (`policy_first`). The refusals are therefore two sets in
the rules. `hard_deny` is what no person can lift: rule 7, the facts, the DDL allowlist, business hours, the
armed repair. `approval_deny` is what an approval settles: rule 1 and the approver-group halves of rules 2 and
4. `deny_reason` is both, and with an approval in the input the decision is `allow` or `refuse` on both.
A rule a deployment adds that no approval may lift goes into `hard_deny`: that set refuses by membership,
whatever the text of its reason, so a reason worded like one of the approval rules' is still a hard refusal.

Asked with no approval in the input, the decision carries an `answer`:

| Answer | When | What else the decision carries |
|---|---|---|
| `refuse` | a hard rule refuses the call, so nobody is asked about it | `deny_reasons`: the hard refusals alone |
| `allow` | a remembered approval covers the call | `grant`: the row's id, its reach, who gave it and when it ends |
| `ask` | otherwise | `offer`: the choices a person may be given, narrowest first; `cluster`: the environment; `max_ttl_hours` |

A remembered approval is a row the agent module keeps when a person approved for more than the one call, and
passes in the input as `grants` (the live rows for the tool). It covers a call only while everything an approval
is checked for holds for it: the same tool, the same environment and the same code hash, a giver who is still
in the approver list (the environment's own group where rules 2 and 4 ask for it), a life that has not ended,
and a reach that fits: `cluster` for every workflow on the environment, `workflow` for the workflow it was
given in, `run` for the workflow run it was given in. The narrowest covering row is the one named.

One key of the data turns remembered approvals on for an environment, and it fails closed. On an environment
that has it, a question offers every choice for every tool; two more keys narrow that for one tool:

| Key | Meaning | Missing |
|---|---|---|
| `envs.<env>.remember_approvals` | remembered approvals are on for the environment | off: every question offers the one call, and rows are ignored |
| `tools.<tool>.remember` | the widest choice a question about the tool may offer: `once`, `run`, `workflow` or `cluster` | `cluster`: every choice is offered. A value that is not a choice reads as `once` |
| `tools.<tool>.max_ttl_hours` | the life of a remembered approval for the tool | 24 |

Lowering a key takes effect at the next decision: rows that no longer fit stop matching, and nothing is deleted.

## Running the tests

CI runs the rule tests through the Go test of this directory, the Bazel target
`//examples/starlark/cdc-ops/policy:policy_test`. `TestRegoRuleTests` runs `cdc_test.rego` in process, as
`opa test` does, and fails unless every test the file declares passed. `TestEngineLoadsTheRuleSet` loads this
directory through the policy engine with the settings above and puts both of the agent module's consults to
it: an approved call allowed, an expired approval and an unlisted tool refused, a call nobody approved yet
put to a person with every choice, a call a remembered approval covers allowed, and a repair without a
repairable record refused before anybody is asked. `TestEngineLoadsARuleADeploymentAdds` loads a copy of
`cdc.rego` with a second file that adds a hard refusal. The same locally:
`bazel test //examples/starlark/cdc-ops/policy:policy_test`.

CI does not run the OPA binary. Before a change to the rules, run the format check, the strict compile and
the rule tests by hand, from the repository root:

```bash
opa fmt --fail -l examples/starlark/cdc-ops/policy
opa check --strict examples/starlark/cdc-ops/policy
opa test examples/starlark/cdc-ops/policy -v
```

Without the binary, the same through the OPA image:

```bash
docker run --rm -v "$PWD/examples/starlark/cdc-ops/policy:/policy:ro" openpolicyagent/opa:1.21.1 fmt --fail -l /policy
docker run --rm -v "$PWD/examples/starlark/cdc-ops/policy:/policy:ro" openpolicyagent/opa:1.21.1 check --strict /policy
docker run --rm -v "$PWD/examples/starlark/cdc-ops/policy:/policy:ro" openpolicyagent/opa:1.21.1 test /policy -v
```
