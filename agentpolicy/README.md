# Policy: the decision point for agent tool calls that need approval

The policy engine the agent module consults about a call of a tool marked `approval_required`. The engine is
Open Policy Agent (OPA) as a Go library, compiled into Maestro together with the default rules in this
directory (`engine.go`, `agent/agent.rego`). Maestro builds the input from facts it holds (the call, the
run's parameters, the code hash, its clock and, when a person approved the call, the recorded approval with
approver, time, hash and expiry) and evaluates `data.maestro.agent.decision` in-process.

## The default is empty

The default rules name no tool, tenant or environment, and they need no data document. With
`require_approval = true` in the agent module and no policy setting (`policy_first` is then on by default):

- every call of a marked tool asks a person;
- the question offers four choices: this call only, the rest of the workflow run, this workflow on the call's
  cluster, or every workflow on that cluster;
- a choice wider than the one call is remembered, and the next matching call runs on it without a question
  (see "Remembered approvals").

Two things let a call run without a question: a remembered approval, and a permission an operator writes
into the data document.

## Permissions

A permission is one item in the data document. It names a tool, a workflow and a cluster, and it lets that
call run with nobody asked. `"*"` stands for every workflow or every cluster. This lets every workflow call
`create_table` on every cluster:

```json
{"agent": {"permissions": [{"tool": "create_table", "workflow": "*", "cluster": "*"}]}}
```

Save it as a file and name the file in the agent module: `policy_data_file = "/etc/config/agent-policy/data.json"`.
The file is read at every decision, so an item added or removed is in effect at the next call.

| Key | Value |
|---|---|
| `tool` | the tool's name. Always a name: an item for every tool would switch the approval off, which is the module's `require_approval` and the tool's own mark |
| `workflow` | the name of the workflow that called the agent, as the remembered approvals page shows it (for a script workflow `<script file>/<workflow>`, for example `maintenance.star/drain`), or `"*"` |
| `cluster` | the cluster the call names (see below), or `"*"`. A call that names no cluster is covered only by `"*"` |

A call that runs on a permission is recorded with `approval_result = not_required`, `policy_decision = allow`
and a reason that names the item: `ran on permission 0 of the policy data (tool create_table, workflow *,
cluster *); nobody was asked`. The number is the item's place in the list.

Permissions act before a person is asked, so they need `policy_first` on: it is on by default with
`require_approval = true`, and `policy_first = true` turns it on without. With `require_approval` off a
marked call does not wait for a person; with a policy setting present the default rules then refuse it for
want of an approval, and a permission is the one thing that lets it run.

## When the policy is asked

The agent module consults the policy when `policy_first` is on (the default with `require_approval = true`)
or when `policy_data_file` or `policy_rules_dir` is set, at two points:

- Before a person is asked, when `policy_first` is on. The input carries no approval, only the live
  remembered approvals for the tool. The answer is `refuse`, `allow` or `ask`. On `refuse` the call ends
  and nobody is asked. On `allow` a permission or a remembered approval covers the call, and the call runs on
  it. On `ask` the call goes on to the approval.
- After the approval, immediately before the call runs. The input carries the approval. The answer is
  `allow` or `refuse`. A marked call that did not wait for a person (`require_approval` off) is put to the
  policy here too, with no approval in its input, so the answer is `allow` only when a permission covers it.

The decision's `answer` field decides the outcome. A call runs only on `allow`; the `allow` field is true
exactly then, and a decision whose `answer` and `allow` disagree, which only other rules than the ones here
can give, is an error that refuses the call. `deny_reasons` explains an `ask` or a `refuse`. A non-empty list
is not by itself a refusal: with `ask` it names what an approval would settle, for example `no approval`. An
engine or data error, an undefined decision and a timeout never let a call run (the module fails closed).
Every decision gets an id and a revision, `policy:<hash of the sources> data:<hash of the data document>`,
both written to the run's decision record, so every executed call can be traced to the rules and the data
that allowed it.

## What the default rules decide

| Asked | Answer | When | What else the decision carries |
|---|---|---|---|
| first, no approval | `refuse` | a rule in `hard_deny` refuses the call, so nobody is asked about it | `deny_reasons`: the hard refusals alone |
| | `allow` | a permission covers the call | `grant`: layer `permission`, the item's place in the list, and what it covers |
| | `allow` | a remembered approval covers the call | `grant`: layer `remembered`, the row's id, its reach, who gave it and when it ends |
| | `ask` | otherwise | `offer`: the choices a person may be given, narrowest first; `cluster`; `max_ttl_hours` |
| with the approval | `allow` | the approval is for this code, names its approver and has not ended | |
| | `refuse` | otherwise | `deny_reasons` |

The refusals are two sets. `approval_deny` is what an approval settles: no approval, an approval for other
code, one without an approver, one that has ended. An approval that carries no expiry (`approval_timeout`
unset) holds as long as the run waits; one that carries an expiry ends at that instant. `hard_deny` is what
no person can lift. The default puts two things there: a call without its own facts (no tool, no code
hash), and a data document of the wrong shape. A document whose `agent` part is not an object, whose
`permissions` is not a list, or that holds an item without a tool by name, a workflow and a cluster refuses
every call until it is fixed. A mistake in the file must never read as "nothing to say".

The cluster a call acts on is the one its tool parameters name: `cluster`, else `cluster_id`, else `env`. A
call that names none acts on no cluster the rules can tell apart, so a question about it offers the one call
and the rest of the run.

## Remembered approvals

A person who is asked may approve for more than the one call. The agent module keeps each such choice as a
row and passes the live rows for the tool in the input as `grants` when it asks first. A row covers a call
only while all of this holds:

- the same tool, the same cluster and the same code hash as the call;
- a life that has not ended;
- a reach that fits: `cluster` for every workflow on the cluster, `workflow` for the workflow it was given
  in, `run` for the workflow run it was given in.

The narrowest covering row is the one the decision names. A permission is named before a remembered
approval: running on it uses up nothing.

Remembering is on by default. Three optional keys of the data document narrow it:

| Key | Meaning | Missing |
|---|---|---|
| `agent.remember_approvals` | `false` turns remembered approvals off: every question offers the one call, and rows are ignored | on |
| `agent.tools.<tool>.remember` | the widest choice a question about the tool may offer: `once`, `run`, `workflow` or `cluster` | `cluster`: every choice is offered. A value that is not a choice reads as `once` |
| `agent.tools.<tool>.max_ttl_hours` | the life of a remembered approval for the tool | 24 |

Lowering a key takes effect at the next decision: rows that no longer fit stop matching, and nothing is
deleted. The page `/system/agent-approvals` lists the rows and revokes one.

A complete data document, every key optional:

```json
{
  "agent": {
    "permissions": [{"tool": "create_table", "workflow": "*", "cluster": "*"}],
    "remember_approvals": true,
    "tools": {"restart_pods": {"remember": "run", "max_ttl_hours": 8}}
  }
}
```

## Loading a full rule set from a directory

A deployment that needs more than the default (which tenant may run which tool, approver groups, checks on a
tool's parameters) loads its own rules: `policy_rules_dir` in `[modules.agent]` names a directory of `.rego`
files.

- The directory replaces the compiled-in rules as a whole. It carries every rule the deployment wants,
  including a copy of `agent/agent.rego` when the default should still apply.
- The shortest rule set is that copy plus one more file in package `maestro.agent` that adds to `hard_deny`.
  A rule there refuses by membership, whatever the text of its reason, and nobody is asked about a call it
  refuses:

  ```rego
  package maestro.agent

  import rego.v1

  hard_deny contains "restart_pods is not allowed on production clusters" if {
      input.tool == "restart_pods"
      startswith(cluster, "prod-")
  }
  ```

- Rules in another package are named with `policy_query` (for example `data.example.rules.decision`). The
  decision is an object with `allow` and `deny_reasons`; `answer`, `grant`, `offer`, `cluster` and
  `max_ttl_hours` are read when present. Rules that give no `answer` send every marked call to the approval
  wait.
- `*_test.rego` and dot-files are skipped. The directory is read at every decision, so a file that changes,
  appears or disappears is in effect at the next one.
- A directory without rules, or rules that do not compile, refuse every marked call until fixed. Run
  `opa check --strict` on the directory first.
- The `policy:` half of the revision is the hash of the files that decided (the same files give the same
  hash whether compiled in or loaded from a directory), and the `rules=` field of the decision log line
  names the directory.

What-if before a change, with the OPA binary or image (the same engine version as `go.mod` pins):

```bash
opa eval -d agentpolicy/agent/agent.rego -d <the data document> -i input.json 'data.maestro.agent.decision'
```

## Layout

The Go import path is `github.com/dsx-ai-factory/remediation-orchestrator/agentpolicy`; the Rego package is
`maestro.agent`, and the source revision hash is computed over the rule sources by base file name.

| Path | What | Loaded as |
|---|---|---|
| `agent/agent.rego` | package `maestro.agent`: the default rules | compiled into the binary (`go:embed`); the decision is `data.maestro.agent.decision` |
| `agent/agent_test.rego` | the rules' tests; each brings the data it needs | not shipped |
| `engine.go` | the engine: embeds the sources, reads the data file when one is named (and the files of a rules directory) at every decision, compiles again only when their content changed, evaluates one query under the caller's deadline | |

The input contract is the Go side: `modules/agent/policy.go` builds the request and reads the answer. A new
input field changes this tree and the Go code in the same change, and the tests here are part of the
pipeline. A second policy package would be one more file here and one more line in the `go:embed` directive.

## Where the rules and the data live

| | Lives in | Changed through | Read back from |
|---|---|---|---|
| The default rules | the Maestro binary: this directory at the commit the release was built from | a pull request here, then a release. The compiled-in rules of a running Maestro cannot be changed; the next row is the one way to run other rules | this tree at the deployed commit; the `policy:` half of the revision on every decision record |
| Other rules, for one deployment | a directory of `.rego` files at `policy_rules_dir` (on Kubernetes, for example, a ConfigMap mounted into the Maestro container) | the deployment's own configuration | the files in the container; the `policy:` half of the revision; the `rules=` field of the decision log line |
| The data document | a JSON file at `policy_data_file`, provided by the deployment (on Kubernetes a ConfigMap mounted into the Maestro container; on a local stack any path). Optional: without it the rules run on an empty document | the deployment's own configuration. A replaced file is in effect at the next decision without a restart | the file itself; the `data:` half of the revision |

A data file that is named and cannot be read, or that is not a JSON object, does not stop Maestro: every
decision is an error, so every marked call is refused until the file is fixed.

The decision log is Maestro's own log: one `policy decision` line per evaluation (tenant, tool, approver,
code hash, decision, answer, deny reasons, decision id, revision) at info level and the complete input at
debug level; the decision id and the revision are on the tool-call row as well.

## Running the tests

CI runs the rule tests through the Go test of this package, the Bazel target
`//agentpolicy:agentpolicy_test`. `rules_test.go` runs `agent/agent_test.rego` in process, as `opa test`
does, and fails unless every test the file declares passed. `engine_test.go` evaluates the compiled policy
(no data file, an empty document, a permission, a malformed document refused, a missing or unreadable file an
error, a replaced file picked up without a restart, a rules directory in place of the compiled-in rules).
`//modules/agent:agent_test` covers the module's input builder and the workflow. The same locally:
`bazel test //agentpolicy:agentpolicy_test //modules/agent:agent_test`.

CI does not run the OPA binary. Before a change to the rules, run the format check and the strict compile
by hand, from the repository root:

```bash
opa fmt --fail -l agentpolicy
opa check --strict agentpolicy
```

Without the binary, the same through the OPA image:

```bash
docker run --rm -v "$PWD/agentpolicy:/policy:ro" openpolicyagent/opa:1.21.1 fmt --fail -l /policy
docker run --rm -v "$PWD/agentpolicy:/policy:ro" openpolicyagent/opa:1.21.1 check --strict /policy
```

`opa test agentpolicy -v` (through the image: `test /policy -v`) runs the rule tests alone, without Bazel.

## Considered alternative: an OPA sidecar

One OPA container per Maestro Pod was built first: the upstream OPA image with the rules layered in, the
data document mounted from a ConfigMap, Maestro posting each input to a loopback port and reading the
answer. Same rules, same data, same decisions. What it adds for a single Go consumer is a second image to
build, tag and pin to the release, a second container to schedule and harden, a network hop that fails
closed, and an HTTP client with its own timeouts; what it would give is a policy engine other programs could
ask, which nothing needs today. OPA's own guidance for one Go consumer is the library, so the engine moved
in-process. The sidecar remains the right shape if a second, non-Go consumer ever needs the same decisions.
