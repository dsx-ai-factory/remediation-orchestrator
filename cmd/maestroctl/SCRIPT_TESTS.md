# Script tests

`maestroctl scripts test` discovers `tests/**/*_test.star` and runs each locally
defined, zero-argument `test_*` function in a fresh process. It uses Remediation Orchestrator's
Starlark interpreter and, when requested, its real test environment and Temporal
execution. It does not contact a deployed Remediation Orchestrator instance.

The runner lists selected files and the discovered test count, prints `PASS` or
`FAIL` as each test finishes, and ends with a summary.
Parallel tests report results in completion order; JUnit reports retain discovery
order.

```sh
maestroctl scripts test
maestroctl scripts test --filter 'test_repair$' tests/repair_test.star
maestroctl scripts test --jobs 2 --junit results.xml
```

Paths and `load()` names are relative to `--repository` (the current directory
by default). Paths escaping that directory, including through symlinks, are
rejected. Directory discovery does not follow symlinked directories. Explicitly
named `.star` files need not have the `_test.star` suffix. No selected tests is
an error.

Tests using `mock_db=True` or no database do not download PostgreSQL. The first
test environment requesting a real database downloads the pinned PostgreSQL
16.8.0 jar. Preparation uses the shared database template lock, so concurrent
tests reuse the installed binaries and migrated template.
The requesting test's timeout includes binary preparation.
The jar comes from the Maven repository in
`MAESTROCTL_POSTGRESQL_REPOSITORY` (default `https://repo1.maven.org/maven2`).
The command checks its SHA-256 and unpacks it under the user cache directory
(`maestroctl/postgresql-16.8.0-<os>-<arch>`), and later runs reuse that tree. For
a repository that needs credentials, supply a URL with a username and password
through `MAESTROCTL_POSTGRESQL_REPOSITORY`, percent-encoding any reserved
characters in those fields. Releases publish Linux amd64 and macOS arm64 binaries; Linux arm64
and macOS amd64 need a source build. Linux builds need glibc 2.28 or newer.

## Ordinary assertions

```python
load("maestro_test", "assert")

def test_arithmetic():
    assert.eq(1 + 1, 2)
```

These tests start no database, Temporal server, or Remediation Orchestrator environment. The
assertions come from the existing vendored Starlark assertion module, including
`assert.eq`, `assert.true`, and `assert.fails`. Test files can also use the
`struct`, `json`, `math` and `time` builtins that scripts have.

`test.functions(path, names)` returns the exact source of the named top-level
functions of a repository file, so a test can run them in its own script
without the rest of that file.

## Real script execution and replay

```python
load("maestro_test", "test", "assert")

def test_answer():
    env = test.environment(
        scripts={"answer.star": "def answer():\n    return 42\n"},
        mock_db=True,
    )
    result = env.call("answer.star", "answer")
    assert.eq(result.value, 42)
    result.replay()
```

`env.call` uses the existing synchronous execute-function workflow. Its result
contains `value`, `workflow_id`, `run_id`, and `replay()`, which replays that
exact run's history. A call's run has no timeout of its own; the case
timeout bounds it. It does not switch to the tenant HTTP workflow-start path.

The test workflow uses Remediation Orchestrator's type-preserving result format so integers keep
their exact values, floats remain floats, and mixed lists/dictionaries retain
their numeric types through Temporal serialization and replay.

Omit `mock_db=True` to use real PostgreSQL. Tests never use a system PostgreSQL. The
first environment of a run that uses PostgreSQL migrates a database, which
later environments copy, so that case takes a few seconds longer.

Every activity keeps its retry policy, but each wait between attempts is a
thousandth as long, and the activity stops after as many attempts as the real
waits would fit into its schedule-to-close timeout. A test of a module error
sees the error after the attempts production would make, within seconds.

`skip_sleep=True` makes sleeps in branches that execute Starlark calls return
at once and move that workflow's time forward by the duration. This includes
script `sleep()` calls and module sleeps in the same branch, so polling loops
with a deadline run to their end without waiting. Background branches created
by module code keep their normal waits until they execute a Starlark call.
This preserves request deadlines implemented with a background sleep.
Each skipped sleep appears in `env.calls("sleep")` with the duration as its
argument, such as `"30s"` or `"1m0s"`. A skipped sleep does not pause the
workflow: other branches and signals do not run during it, so a loop
that sleeps while it waits for another branch or a signal never ends. Skipped
sleeps in parallel script branches add up. Each workflow keeps its own time, so
child workflows and a workflow that continues as new start from real time.
Timers, such as those behind `patterns.wait` and `patterns.timeout`, still wait
in real time, and so do activities and PostgreSQL.

For real bundles, use `test.environment(manifest="deployments/example/tenants/team/maestro.yaml")`
instead of `scripts`. The manifest is the tenant path you would pass to
`maestroctl scripts prepare`, and the repository root must contain `maestro-repository.yaml`.
The case prepares the bundle as `maestroctl scripts prepare` does, so it includes
root shared scripts and the scripts that `template_registry.bzl` generates for
that tenant.
`scripts` may be combined with `manifest`: a script replaces the bundle script
with the same name, and any other is added.
A `scripts` value ending in `.star` with no newline is a repository-relative
path, so a test can load a whole script that no manifest selects, such as
`scripts={"sample.star": "examples/sample.star"}`.
`template_config={"template": "NAME = \"value\"\n"}` sets settings of a template
for this environment, above the tenant's variant config. A name that config
does not set is rejected, and `template_config` needs `manifest`.
A config line that reads a set name now runs before the setting and fails, as
it does when a variant config sets the name, so also set every name derived
from it.
Pass an explicit TOML string as `config` for module configuration, or a list
of them, each deep-merged over the ones before it. No deployment configuration
or credentials are loaded automatically. An argument of `test.environment` that
is `None` counts as absent, so a helper can pass its own optional arguments
through.

PostgreSQL-backed environments expose `env.sql.execute(statement, args={})` and
`env.sql.query(statement, args={})`; query results are lists of column-name
dictionaries. UUID columns become canonical strings, and SQL NULL becomes `None`,
including inside UUID arrays. Other supported scalar values retain their types.
Use named parameters such as `@value` with `args={"value": 42}`. There is no
option to connect these helpers to an external database.

## Workflows, schedules and recorded calls

`env.start(script, workflow, args={}, actor="")` starts a registered workflow
through Remediation Orchestrator's script API, as a user does, and returns without waiting.
`actor` sets the user who starts it.
`env.workflow(workflow_id)` wraps an existing workflow, such as one a script
started. `env.trigger_schedule(schedule_id)` first creates the schedules the
environment's scripts declare, then triggers one; a schedule `"nightly"` in
`repair.star` has the ID `"schedule_repair-nightly"`. Each returns a run with
`workflow_id`, `run_id` and `wait()`; `run_id` is the workflow's latest run
when the call returns. Script workflows return no value, so
`wait()` returns `None`, and it fails with the workflow's error. A schedule
skips a trigger while its previous run is still going, so `wait()` for a
triggered run before triggering the same schedule again.

`env.schedules()` also creates the declared schedules, then returns them sorted
by script and name. Each has `id`, `script`, `workflow`, `cron` (the declared
cron list), `args` (a dict of the workflow arguments the schedule passes) and
`skip_indexing`.

`env.calls(name="")` lists the module calls the environment's scripts made, in
order, including those of child and scheduled workflows. Pass a name such as
`"slurm.drain_node"` to filter. Each record has `name`, `args`, `kwargs`,
`workflow_id` and `time` (workflow time). A call is recorded when the script
makes it, so one that a disabled feature flag holds or rejects still appears.
Replayed calls are not recorded, and return values are not kept. Arguments are
recorded as modules receive them: tuples become lists, and sets and other
iterables become the string `"iterators_cannot_be_indexed"`. A module's own
struct, such as an `http.RetryPolicy`, becomes a plain struct with the same
fields, so a failed assertion shows them.

```python
run = env.start("repair.star", "repair", args={"node_id": "node1"})
run.wait()
assert.eq([c.args for c in env.calls("slurm.drain_node")], [["node1", "repair"]])
```

`env.on_activity(activity, fn, retry=True)` runs `fn` before every attempt of an
activity, named `"module/name"` as Temporal registers it, such as `"http/get"`
or `"slurm/get_node_by_key"`. A later registration for the same activity
replaces the earlier one. `fn` receives a struct with `activity`, `attempt`
(from 1) and `args`, the activity's arguments decoded from JSON. Returning
`None` lets the attempt run; returning a string fails the attempt with that
message, and the activity retries as it would for any error. With `retry=False`
the string fails the activity without retrying, as a script sees an error once
the activity's retries run out. An error raised in `fn` fails the attempt and
the test. Callbacks run only while the test waits in `env.call`, `wait()` or a
simulated cluster's Slurm sync, so they can use `env.sql` and other test values.
A callback sees every attempt of its activity, including those of the Slurm
sync, which runs `ssh/bash`.

```python
def flaky(call):
    if call.attempt == 1:
        return "connection reset"
    return None

env.on_activity("http/get", flaky)
```

## Simulated Slurm clusters

`test.mcs(cluster=...)` builds a simulated cluster from the MCS cluster TOML
(`[[node]]`, `[[reservation]]`, `[[fault]]`). A value ending in `.toml` is a
path next to the test file; any other value is TOML text. `[[fault]]` scenario
paths also resolve next to the test file.

```python
load("maestro_test", "test", "assert")

def test_drain():
    cluster = test.mcs(cluster="cluster.toml")
    env = test.environment(manifest="deployments/example/tenants/team/maestro.yaml", mcs=cluster)
    env.call("repair.star", "drain", args={"node_id": "node1"})
    assert.eq(cluster.node("node1").state, ["IDLE", "DRAIN"])
```

Passing the cluster as `mcs=` runs the environment's real `ssh`, `command` and
`slurm` modules against it over a loopback SSH server. The environment needs
PostgreSQL, so `mock_db=True` is rejected. Each node gets a node registry row
named by its `serial`, or by its `id` when it has none, with `id` as the
hostname and the node's `tags` list as its registry tags; commands reach the
same simulated node by either name. The first
Slurm sync finishes before `test.environment` returns, and a script that starts
waiting for a sync with `slurm.poll_until_last_update_after` starts one at
once. The harness replaces any
`[modules.ssh]` in `config` with its own, which sets `user`, `password`,
`allow_insecure_host_key`, `dial_address` and `command_retry_wait` (1s). It
also enables the `history` module, which the `slurm` module needs, and sets
these keys, which override the same keys in `config`:

- `[modules.command]`: `default_timeout` (30s), `execution_method`
- `[modules.slurm]`: `sync_enabled`, `cluster_id`, `sync_interval` (1s),
  `polling_interval_override`, `scontrol_node_tag`, `breakfix_batch_size`

`test.mcs(cluster=..., sync_interval="1h")` sets a longer `sync_interval`, so a
change a script makes with `wait_for_sync=False` stays stale until a sync the
test or a script starts.

A cluster serves one environment. Its methods:

- `cluster.scontrol(command)` applies an scontrol command, for example
  `"update nodename=node1 state=RESUME"`, then waits for a Slurm sync.
- `cluster.inject(node, scenario)` starts an MCS scenario (a file or directory
  next to the test file, or TOML text) on a node, then waits for a Slurm sync.
  `[[sample]]` paths resolve next to the scenario file, or next to the test
  file for TOML text.
- `cluster.node(node)` returns the node's `id`, `state` (as scontrol lists it,
  base state first), `reason`, `reservations` and `partitions`.
- `cluster.on_command(node, substring, responses)` answers matching commands
  from a list of dicts with `stdout`, `stderr`, `exit_code` and `disconnect`.
  Responses bypass MCS state changes, serve in order and repeat the last.
  Static routes match the complete SSH input before execution, including grouped
  scripts. `{"disconnect": True}` drops the session; SSH retries consume the
  next response, and repeated disconnects fail the workflow call.
- `cluster.on_render(node, substring, handler, nodes=None)` calls `handler(call)`
  after MCS applies the command's state changes. Return `None` to try the next
  matching render route, or a dict with `stdout`, `stderr` and `exit_code` (defaults:
  `""`, `""`, `0`);
  `disconnect` is unsupported. Custom responses override samples too.

  Bridge targets `""`, `"default"`, and `"unknown"` use the `mcs-scontrol` route
  unless they name a real node. Other unknown targets do not acquire that route.

  `call` has `target`, `command`, per-route 1-based `sequence`, `mode`, `action`,
  `node`, `nodes` and `env`. `env` is a frozen dict of the current SSH command's
  environment; absent variables are omitted. It never inherits the simulator's
  process environment. Capture is limited to 1 MiB; managed command exports
  override SSH session values. `action` has `matched`, `succeeded`, `outcome`, `name`,
  `kind`, `from_state`, `to_state` and `scenario_id`.

  `node` has `id`, `serial`, `state`, sorted `faults` and `failing_checks`,
  `failed_details`, sorted `attempts`, and `scenario` (`id`, `total_checks`).
  Faults have `id`, `kind`, `component`, `metadata`; failure details, keyed by
  check name, have `name`, `error`, `errors`, `action`.
  `nodes` contains these values keyed and inserted in node-ID order. The command
  node's entry, when included, is `call.node`. Every node carries its own scenario
  ID and configured check total; a node without a scenario has `id=""` and
  `total_checks=0`.

  `nodes=None` captures the whole cluster; a list captures only those node IDs
  or serials. Invalid entries fail registration. `nodes=[]` leaves `call.nodes`
  empty; `call.node` is always available. Select only the nodes the handler needs
  to avoid copying the whole cluster. These values reflect state after the
  command, and editing them does not change MCS.

  Each executed primitive independently matches render routes, longest substring
  first, then lexicographically for equal lengths. The first response wins; if
  every matching handler returns `None`, normal Go rendering runs. Errors stop
  the chain. Trying another handler never reapplies command effects.

  `command` preserves original quoting. Within a grouped script, callbacks for
  the same route share a `sequence` value; sequence numbers may have gaps.
  Each handler sees only its configured `nodes`, without restricting command
  execution or Go rendering.

  Commands rejected before rendering, such as an invalid target or unsupported
  script syntax, do not call a handler. Grouped-script primitive matching omits
  shell redirection such as `>/dev/null` and error-handler syntax. A standalone
  command retains its original text for matching.

  For `mcs-scontrol`, `node` is the bridge's first node by ID, not necessarily
  the updated node. Use explicit command targets and `nodes` for cross-node
  reports; `action` describes the applied action.

  Errors or invalid returns fail the command and test. Failed `assert.*` calls
  record a failure but let the handler continue; `{"exit_code": 1}` fails only
  the simulated command. Callback failures never roll back applied state changes.

  Callbacks run serially while the test thread waits. They can inspect snapshots
  and call `s3.put`, but creating/closing environments, starting workflows,
  waiting for results, or synchronizing schedules/MCS state fails immediately
  to prevent deadlock. Prepare those resources outside the renderer.

  This cross-node renderer captures only the compute pair:

  ```python
  def cluster_probe(call):
      failed = [node.id for node in call.nodes.values() if node.faults]
      return {"stdout": ",".join(failed) + "\n"}

  cluster.on_render("management", "pair-probe", cluster_probe,
                    nodes=["node-01", "node-02"])
  ```

- `cluster.command(node, command)` runs a command on a node outside any
  script, as an out-of-band action such as a BMC reset would, then waits for a
  Slurm sync. It returns `stdout`, `stderr` and `exit_code`.
- `cluster.queued_job_pressure(enabled)` simulates a deep job queue. While it
  is on, every idle, undrained node without a reservation is allocated a job
  after the next command the cluster applies, and adding an allocated node to a
  reservation fails with `Requested nodes are busy`.

The initial whole-input choice across both route types uses the longest
substring, then lexicographically first; an exact tie favors `on_command`.
If a render route wins, execution uses the per-primitive renderer chain above.
Unregistered commands keep normal MCS
rendering. Use `"mcs-scontrol"` for the `slurm` module's `scontrol update`;
Slurm sync's `scontrol show` cannot be overridden. `cluster.command` bypasses
both route types.

A `node` argument is the node's `id` or `serial`. scontrol commands name
nodes by `id`, and an unknown name fails as it does in Slurm.

## Fake external services

Create fakes inside test functions, before the environment, and put their
addresses into `config`. They stop after the test's environments close.

`test.http_fake(routes, tls=False)` serves a route table. A key is
`"METHOD /path"`, optionally followed by `name=value`, which the request must
carry as a header, form field or query parameter, or by a JSON object, which
the request's JSON body must contain: nested objects match as subsets, and other
values must be equal. The value may contain spaces. A route with a matcher
takes precedence over one without; among matching routes the first listed
wins. A value is a list of responses, dicts with `status` (200 by default),
`json` or `body`, `headers` and `delay`, a duration such as `"2s"` to wait
before answering. Each route serves its responses in order and repeats the
last; a request no route matches gets 404. `tls=True`
serves HTTPS with a self-signed certificate. The fake has `url` and
`requests(route="")`, which lists the requests it received, or those one route
key served, each with `route` (`None` when unmatched), `method`, `path`,
`headers` (first value of each), `body` and `json` (`None` when the body is not
JSON).

```python
api = test.http_fake({
    "POST /token grant_type=client_credentials": [{"json": {"access_token": "t"}}],
    "GET /items": [{"status": 503}, {"json": {"items": []}}],
})
env = test.environment(manifest=MANIFEST, mock_db=True, config='''
[modules.http]
''')
```

`forwards={"node1.bmc:443": bmc}` on `test.environment` routes TCP connections
the `ssh` module tunnels through its jump host to fakes (created with `tls=True`
for redfish, which speaks HTTPS), such as the `redfish`
module's tunnel to `<node_hostname>.<bmc_network>:443`, or `<node_hostname>:443`
when `bmc_network` is empty. Any other target is rejected. The harness serves
the jump host on loopback and replaces `[modules.ssh]` as it does for
simulated Slurm clusters, so the `ssh` module dials the harness whatever the
tunnel host, and the test sets any `[modules.redfish]` `tunnel_host` and its
`secrets`. With `mcs=`
too, both share one SSH server.

```python
rpc = test.http_fake({
    'POST /rpc {"call": "list"}': [{"json": {"items": []}}],
    'POST /rpc {"call": "get", "args": {"id": 7}}': [{"json": {"id": 7}}],
})
```

`test.grpc_fake(routes, tls=False)` serves unary gRPC calls. A key is a full
method name such as `"/grpc.health.v1.Health/Check"`, which must be in Remediation Orchestrator's
proto registry. A value is a list of responses, dicts with `json`, converted to
the method's output message (an unknown field fails the test), or `code`, a gRPC
status name such as `"NOT_FOUND"`, and an optional `message`. Each route serves
its responses in order and repeats the last; an unrouted method gets
`UNIMPLEMENTED`. The fake's `address` is its `host:port`. `tls=True` serves mTLS
for the name `localhost` and requires a client certificate; the fake then also
has `ca_path`, `client_cert_path` and `client_key_path`, PEM files a test puts
in module configuration such as `[modules.nico]` `admin_*` settings. A module
whose configuration cannot name an endpoint takes the fake through
`grpc_fakes` on `test.environment`, a dict from module name to a `tls=True`
fake, such as `grpc_fakes={"nebius": fake}`. The module trusts that fake and
presents its client certificate without any configuration; a test routes the
module's own token exchange itself. A name the maestroctl build has no such module for fails the test.

`test.jira(connection)` starts Remediation Orchestrator's Jira simulator for one `jira` module
connection. Unlike a route table it keeps the work items, comments, properties,
remote links and transitions a script writes, so a script reads back its own
writes. Pass it, or a list of connections, as `jira=` on `test.environment`,
which adds the connection's `[modules.jira.connections.<name>]` settings. The
`test` connection has the projects `TEST` and `DEMO`; an unknown name fails and
lists the connections there are. The public build has no Jira simulator, so
there `test.jira` fails and a test serves Jira with `test.http_fake`.

```python
env = test.environment(manifest=MANIFEST, mock_db=True, jira=test.jira("test"))
```

`test.teleport_fake(nodes=[...])` serves the Teleport node listing the
`teleport` module uses. A node is a dict with `hostname`, `name` (the hostname
by default) and `labels`. Label filters and the `hostname` search keyword match
as in Teleport. Set `[modules.teleport]` `identity_path` and `proxy_address` to
the fake's `identity_path` and `address`. The
[module reference](../../modules/teleport/README.md) lists the other keys.

```python
fake = test.teleport_fake(nodes=[{"hostname": "node1", "labels": {"rack": "a"}}])
env = test.environment(mock_db=True, scripts={"nodes.star": SCRIPT}, config='''
[modules.teleport]
identity_path = "%s"
proxy_address = "%s"
''' % (fake.identity_path, fake.address))
```

`test.s3(objects={...})` serves one in-memory bucket named `test`. A value is
the object's body, or a dict with `body` and `size`, which object metadata
reports instead of the body's length. `put(key, body)` writes or replaces an
object while the test is running, and `objects()` returns every object,
including those scripts or callbacks wrote, as a dict from key to body.

```python
bucket = test.s3(objects={"logs/a.txt": "alpha"})
env = test.environment(manifest=MANIFEST, mock_db=True, config='''
[modules.objectstore]
bucket_name = "test"
access_key_id = "fake"
secret_access_key = "fake"
base_endpoint = "%s"
''' % bucket.url)
```

An `aws` module config in a test sets `region`, fake `access_key_id` and
`secret_access_key`, leaves out `role_arn`, and points `endpoint_override` at a
fake. Without keys the AWS SDK signs with the machine's own credentials, and
`role_arn` sends a request to the real AWS STS.

`test.rsa_key()` writes a new 2048-bit RSA private key (PKCS #1 PEM) into the
case directory and returns its `path` and `pem`, for modules that sign their
requests with a key file or an inline key.

`test.exec(argv, stdin="", env={}, files={})` runs a local program, such as one
a script ships to its nodes, in a new directory. `files` maps relative paths to
contents written there first, and `env` adds to the test's environment. It
returns `exit_code`, `stdout`, `stderr` and `files`, every file in the directory
afterwards, including the seeded ones. A program that cannot start fails the
test; a non-zero exit does not.

## Isolation and failures

Create environments inside test functions, not at file scope. They close
automatically after each test, including on failure; `env.close()` may also close
one early. Their HTTP test APIs listen only on loopback.
An assertion, script error, worker crash, timeout, or cleanup failure
makes the command fail. A script error from `env.call` or `wait()` includes
the Starlark backtraces of the scripts that failed. Remaining independent cases
still run. Failed tests are
not retried. Output and JUnit include the captured logs of failed cases only.

The default case timeout is two minutes, including loading and setup. A literal
file-level `TEST_TIMEOUT = "5m"` changes it; `--timeout` overrides that value.
Cancellation allows ten seconds for cleanup, then terminates the worker process
group and stops any remaining PostgreSQL instance in the case-owned directory.

These are trusted repository tests, not an operating-system security sandbox.
Real provider configuration can make real calls. Use explicit local test
configuration. Named Go mock factories, further protocol simulators and gate
helpers will be adapted as specific test conversions need them; they are not
exposed by this command yet.
