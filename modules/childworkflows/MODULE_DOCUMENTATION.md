# childworkflow Module

The `childworkflow` module lets a Starlark workflow launch other Remediation Orchestrator workflows as children. The parent gets a handle back immediately and can either block for the result or use `patterns.select()` to wait on multiple children concurrently.

## Starlark namespace

Scripts access this module as `childworkflow`.

## API

### `childworkflow.run_workflow(script_name, workflow_name, args, workflow_id="", detached=False, parent_close_policy=childworkflow.ParentClosePolicy.ABANDON)`

Launches a child workflow and returns immediately.

| Parameter | Type | Description |
|---|---|---|
| `script_name` | `string` | Registered Remediation Orchestrator script containing the child workflow (e.g. `"my_child.star"`). |
| `workflow_name` | `string` | Starlark function name to invoke in the child script. |
| `args` | `dict` | Arguments dict passed to the child workflow function. |
| `workflow_id` | `string` | *(optional)* Explicit Temporal workflow ID. If empty, Remediation Orchestrator generates one. |
| `detached` | `bool` | *(optional, default `False`)* If `True`, launch the child on a disconnected workflow context so parent-context cancellation, including REPL cell exit, does not propagate to the child. The parent-close policy still applies. |
| `parent_close_policy` | `int` | *(optional, default `childworkflow.ParentClosePolicy.ABANDON`)* Temporal policy applied to a running child after the parent closes, including completion, failure, cancellation, or termination. Applies even when `detached=True`. Unsupported values use `ABANDON`. |

**Returns:** `ChildWorkflowHandle`

### `childworkflow.ParentClosePolicy`

These constants use Temporal's enum names and numeric values.

| Constant | Effect when the parent closes |
|---|---|
| `TERMINATE` | Terminate the child. |
| `ABANDON` | Leave the child running. This is the default. |
| `REQUEST_CANCEL` | Request cancellation of the child, allowing it to handle the request. |

#### Interaction with `detached`

Parent-context cancellation and parent closure affect the child separately:

- With `detached=False`, canceling the parent's context sends a cancellation request to the child, regardless of `parent_close_policy`. The parent can still be running while it handles cancellation. If the script workflow is canceled while `run_workflow` waits for an attached child to start, `run_workflow` returns at once, and the handle's `get()` reports an `exception`.
- Before a canceled script workflow closes, or continues as new after a restart-with-latest command that arrived while its handlers ran, it makes a best-effort attempt of about a minute to send this request to its still-running attached children, including children it was still starting. It does not wait for them to finish. This also applies when the cancellation arrives after the script returned but before the workflow closes.
  - The worker sends the requests in a local activity, which needs no free slot under the pending-activity limit. History records no child list; on failure it records only how many requests failed out of how many.
  - Each request names the child's first run, so it follows the child across continue-as-new but never reaches another workflow that reused the ID.
  - The one-minute limit applies per workflow task, not wall-clock time. If the task fails or times out before recording the attempt, for example because new events arrived during a slow attempt, a later task runs it again. Children can then get the request more than once, which is harmless because cancellation is idempotent, and the parent can stay open longer than a minute.
- A script workflow that accepts a restart-with-latest command retires its old run before it continues as new, even while `on_cancel` runs. After that:
  - Every further call by the old script, its `on_cancel` and `on_failure` handlers, their threads, or a child's `workflow_id` function fails. `run_workflow` starts no child, even one it was preparing, and a `get()` that resumes issues no new result query.
  - On a worker that installs the command fence (the maestro worker and the script replayers do; see `temporalutil.CommandFenceInterceptor`), a native call already running at retirement, such as `bcm.get_server_status` waiting on a feature flag, starts no activity, local activity or child workflow and sends no signal or cancellation request to another workflow, such as a rate limiter request, whether through module helpers or the Temporal SDK. Only trusted cleanup runs: an operation's own cleanup after cancellation, such as stopping an SSH command, and the session and child cleanup described here. The run may still record bookkeeping such as version markers.
  - A custom worker without the fence keeps the earlier behavior. Every worker and replayer that replays histories recorded with the fence must install it, last among its interceptors.
  - Retirement cancels the `on_cancel` handler's context. Waits that observe cancellation stop, but the handler need not return. If it resumes, it cannot start new work. A canceled workflow then cancels its attached children as above. A plain restart happens in a run that was not canceled before the command. It does not cancel the script's own context, so its running operations continue. Its detached and attached children are left to their parent-close policy. Issued work is not retracted.
  - Session cleaners of a canceled or retired run remove its `signalstore` waiters, including registered pollers', release its `claim` allocations and drop its `mqtt` subscriptions with local activities, which need no pending-activity slot. History records only a waiter count or a short error. A plain restart with nothing to wait for continues as new without waiting for the old script, so cleaners the script has not reached do not run in the old run.
  - MQTT subscriptions live in the memory of the worker process that registered them. Local cleanup removes only those held by the worker running the workflow task, as remote cleanup removes only those of the worker that runs it.
  - The run does not wait for the `on_cancel` handler to return. Before it continues as new, it waits up to 10 minutes in total for tracked SSH calls whose contexts are canceled, whatever canceled them. Tracked calls are `nico.ssh_bash` and the `ssh` module's versioned bash execution. Other finalizers can also delay the close.
  - A canceled workflow that does not restart runs its `on_cancel` handler as before.
- A run started by an earlier release adopts this behavior at its first close or restart decision: when it is canceled and its script returns, when it accepts a restart, or when it finishes a skip-indexing run. Session cleanup, such as removing a canceled call's waiter, is not such a decision. A fenced retirement runs local cleanup without consulting the cleanup version. Otherwise all session cleaners share one version, `closing-run-cleanup-local-activity`. A closing run decides it independently of the close-lifecycle version, `script-workflow-close-lifecycle`. A run that decided the close lifecycle before its worker was upgraded, such as a canceled run that ignored a restart-with-latest command, keeps the earlier behavior until it closes: it ignores later restarts after cancellation, cancels attached children when its script returns, and records a skip-indexing completion with a remote activity.
- Once the parent closes, Temporal applies `parent_close_policy` to any child still running, even when `detached=True`.

The following table assumes the child is still running at each stage:

| `detached` | `parent_close_policy` | On parent-context cancellation | When the parent closes |
|---|---|---|---|
| `False` | `ABANDON` | Request child cancellation. | Leave the child running. |
| `False` | `TERMINATE` | Request child cancellation. | Terminate the child. |
| `False` | `REQUEST_CANCEL` | Request child cancellation. | Request child cancellation. |
| `True` | `ABANDON` | No propagated cancellation request. | Leave the child running. |
| `True` | `TERMINATE` | No propagated cancellation request. | Terminate the child. |
| `True` | `REQUEST_CANCEL` | No propagated cancellation request. | Request child cancellation. |

Use `detached=True` together with `parent_close_policy=childworkflow.ParentClosePolicy.ABANDON` when the child must survive both parent-context cancellation and parent closure. `ABANDON` alone does not prevent context cancellation from reaching the child, and `detached=True` alone does not override the parent-close policy.

For REPL launches, set `detached=True` to prevent the cell's context cancellation on exit from reaching the child.

To propagate parent-context cancellation and terminate any still-running child when the parent closes:

```python
handle = childworkflow.run_workflow(
    "child.star", "repair", {"node": node},
    detached=False,
    parent_close_policy=childworkflow.ParentClosePolicy.TERMINATE,
)
```

### `ChildWorkflowHandle`

Returned by `run_workflow()`. Has these attributes and methods:

| Member | Type | Description |
|---|---|---|
| `workflow_id` | `string` | Child's Temporal workflow ID. Available immediately after launch. |
| `run_id` | `string` | Child's Temporal run ID. |
| `get()` | method | Blocks until the child completes. Returns `WorkflowResult`. |

Handles can also be used as dict keys in `patterns.select()` for event-driven concurrency (see below).

### `WorkflowResult`

Returned by `handle.get()`.

| Field | Type | Description |
|---|---|---|
| `status` | `string` | `"passed"` if the child returned normally, `"failed"` if it called `fail()`, `"exception"` for infrastructure errors. |
| `data` | `string` | JSON-encoded return value from the child. Use `json.decode(result.data)` to parse. Empty on failure. |
| `err` | `string` | Error message when status is `"failed"` or `"exception"`. Empty on success. |
| `workflow_id` | `string` | Child's Temporal workflow ID. |
| `run_id` | `string` | Child's Temporal run ID. |

## Usage patterns

### Launch one child and wait

```python
handle = childworkflow.run_workflow("child.star", "my_child", {"node": node})
result = handle.get()

if result.status != "passed":
    fail("child failed: " + result.err)

data = json.decode(result.data)
```

### Concurrent children with `patterns.select()`

Launch multiple children and process results as they complete:

```python
handles = []
for node in nodes:
    h = childworkflow.run_workflow("child.star", "health_check", {"node": node})
    handles.append(h)

remaining = list(handles)
for _ in range(len(handles)):
    cases = {}
    for h in remaining:
        cases[h] = lambda p: p.value

    winner = patterns.select("process", cases)
    result = winner.get()

    # Process result, remove completed handle from remaining
    remaining = [h for h in remaining if h.workflow_id != result.workflow_id]
```

### Batch with concurrency control

Keep at most N children running at once by backfilling as slots free up:

```python
BATCH_SIZE = 2
remaining = []
next_idx = 0

# Fill initial window
for _ in range(min(BATCH_SIZE, len(nodes))):
    h = childworkflow.run_workflow("child.star", "check", {"node": nodes[next_idx]})
    remaining.append(h)
    next_idx += 1

# Process completions, backfill from queue
for _ in range(len(nodes)):
    cases = {}
    for h in remaining:
        cases[h] = lambda p: p.value

    winner = patterns.select("batch", cases)
    result = winner.get()
    remaining = [h for h in remaining if h.workflow_id != result.workflow_id]

    if next_idx < len(nodes):
        h = childworkflow.run_workflow("child.star", "check", {"node": nodes[next_idx]})
        remaining.append(h)
        next_idx += 1
```

## History events

Record child workflow lifecycle events for observability using the `history` module:

```python
history.record_v2(cluster_id, node, history.CHILD_WORKFLOW_SCHEDULED,
    tags={"operation": "firmware_update", "child_workflow_id": handle.workflow_id})
```

Available enum values on the `history` module:
- `history.CHILD_WORKFLOW_SCHEDULED` -- Parent scheduled the child for execution.
- `history.CHILD_WORKFLOW_STARTED` -- Child began executing.
- `history.CHILD_WORKFLOW_COMPLETED` -- Child finished (check result.status for outcome).

## Error handling

Launch failures do not crash the parent. Instead, `handle.get()` returns a `WorkflowResult` with `status = "exception"`. This lets the parent decide how to handle failures (retry, skip, escalate).

Child workflows that call `fail()` return `status = "failed"` with the error in `result.err`. Infrastructure errors (Temporal timeouts, network issues) return `status = "exception"`.

## Configuration

No `local_config.toml` entry is needed. The module is registered automatically when Remediation Orchestrator starts. It requires no external service connections -- it uses the existing Temporal infrastructure.

## Go implementation

The module is implemented in `modules/childworkflows/module.go`. It delegates to `core.Maestro.ExecuteChildWorkflow()` which handles script loading, validation, and Temporal child workflow execution. The `ChildWorkflowHandle` implements `patterns.EventSourceProvider` so it works with `patterns.select()`.

## Examples

See `examples/starlark/childworkflows_nodeps/` for self-contained examples that work with local development (no external dependencies). See `examples/starlark/childworkflows/` for examples that use additional modules like BCM readiness gates.
