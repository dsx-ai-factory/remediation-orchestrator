# childworkflow Module

The `childworkflow` module lets a Starlark workflow launch other Remediation Orchestrator workflows as children. The parent gets a handle back immediately and can either block for the result or use `patterns.select()` to wait on multiple children concurrently.

## Starlark namespace

Scripts access this module as `childworkflow`.

## Choose how a child outlives its parent

Two independent options of `run_workflow` decide what happens to a running child when its parent stops:

- `detached` controls whether canceling the parent also requests cancellation of the child. An attached child (`detached=False`, the default) gets the request when its launch context is canceled. A detached child (`detached=True`) does not. REPL cell exit cancels the cell's context, so it counts as a parent cancellation. An `on_cancel` handler runs on a disconnected context, so an attached child it launches with `ABANDON` survives the parent's cancellation and closure unless a restart retires the run, which cancels that context.
- `parent_close_policy` controls what Temporal does to a still-running child once the parent closes, whether the parent completed, failed, was canceled or was terminated. It applies even when `detached=True`.

To keep a child running after the parent is canceled and after the parent closes, set both:

```python
handle = childworkflow.run_workflow(
    "child.star", "repair", {"node": node},
    detached=True,
    parent_close_policy=childworkflow.ParentClosePolicy.ABANDON,
)
```

`ABANDON` alone does not stop a parent cancellation from reaching an attached child, and `detached=True` alone does not override `TERMINATE` or `REQUEST_CANCEL`. Use this form for REPL launches whose child must keep running after the cell exits.

To stop the child with its parent, keep it attached and terminate any child still running when the parent closes:

```python
handle = childworkflow.run_workflow(
    "child.star", "repair", {"node": node},
    detached=False,
    parent_close_policy=childworkflow.ParentClosePolicy.TERMINATE,
)
```

The following table covers children launched from the script's own context, such as the main workflow function, and assumes the child is still running at each stage:

| `detached` | `parent_close_policy` | When the parent is canceled | When the parent closes |
|---|---|---|---|
| `False` | `ABANDON` | Request child cancellation. | Leave the child running. |
| `False` | `TERMINATE` | Request child cancellation. | Terminate the child. |
| `False` | `REQUEST_CANCEL` | Request child cancellation. | Request child cancellation. |
| `True` | `ABANDON` | No cancellation request. | Leave the child running. |
| `True` | `TERMINATE` | No cancellation request. | Terminate the child. |
| `True` | `REQUEST_CANCEL` | No cancellation request. | Request child cancellation. |

### Canceled parent compared with a normal return

Only a canceled parent makes a deliberate attempt to cancel its attached children:

- When a script workflow is canceled, it tries for about a minute, before it closes, to request cancellation of each still-running attached child whose launch context is canceled, including children it was still starting. It does not wait for the children to finish. This also covers a cancellation that arrives after the script returned but before the workflow closed. A run that skips indexing and is already canceled sends this request before it records its completion time, which keeps the time the run closed. A cancellation that arrives while that completion time is being recorded is handled after it. The run decides to send the request only once, so it issues no second attempt of its own; the worker can still repeat a request, as described in [Child cancellation requests](#child-cancellation-requests). The attempt is best effort: if it fails or runs out of time, the parent still closes, and the child then gets only what `parent_close_policy` does.
- When the script returns normally or fails without being canceled, the parent makes no such attempt. As the run closes, it cancels the context its attached children were launched with, so Temporal may still send them a cancellation request, but delivery is not guaranteed. An attached child may therefore be canceled or keep running, after which `parent_close_policy` applies. To guarantee that a child survives the parent, launch it with `detached=True` and `ABANDON`. If children should stop when the parent finishes, use `TERMINATE`, or `REQUEST_CANCEL`, which asks the child to stop but does not force it.
- If the script workflow is canceled, and with it the context of a `run_workflow` call still waiting for an attached child to start, `run_workflow` returns at once, and the handle's `get()` reports an `exception`. The canceled parent's cleanup still covers that child. A launch from an `on_cancel` handler's disconnected context keeps waiting for the start.

### Restart with latest

A script workflow that accepts a restart-with-latest command retires its old run and continues as new, even while its `on_cancel` handler runs:

- If the run is canceled before it closes, whether before or after the command arrives, it requests cancellation of those attached children as described above before it continues as new.
- A plain restart happens in a run that is not canceled before it closes. It does not cancel the script's own context, so its running operations continue, and its attached and detached children are left to their parent-close policy. Work already issued is not retracted.
- After retirement, every further call by the old script, its `on_cancel` and `on_failure` handlers, their threads, or a child's `workflow_id` function fails. `run_workflow` starts no child, even one it was preparing, and a `get()` that resumes issues no new result query.
- Retirement cancels the `on_cancel` handler's context. Waits that observe cancellation stop, but the handler need not return, and the run does not wait for it. If the handler resumes, it cannot start new work.
- Before the run continues as new, it waits up to 10 minutes in total from retirement for tracked SSH calls whose contexts are canceled, whatever canceled them, to finish their cleanup. This includes calls canceled during finalization, even when only the operation was canceled, as by `patterns.wait`, and the run itself was not. Only a canceled run performs the explicit attached-child cleanup. Tracked calls are `nico.ssh_bash` and the `ssh` module's versioned bash execution. Other finalizers can also delay the restart.

A canceled workflow that does not restart runs its `on_cancel` handler as before.

### Cleanup of waiters and other session state

A `signalstore` wait removes its waiter when the wait ends, including on cancellation. If session cleanup runs in a canceled or retired run, it removes the run's remaining waiters, including poller waiters that have exhausted their delivery attempts. It also releases `claim` allocations and drops `mqtt` subscriptions. These local activities need no pending-activity slot. Normal completion uses the existing remote cleanup, which skips exhausted waiters.

A plain restart with nothing to wait for continues as new without waiting for the old script, so cleanup the old script has not reached does not run in the old run. On a worker with the command fence (see [Command fence](#command-fence)), if a `signalstore` session cleanup is in progress when the run retires, the run waits for it within the same 10-minute budget. A cleanup still waiting on its remote query or on a remote removal stops waiting at once, even in a context that cancellation does not reach, and removes the run's waiters with a local activity. The run's local removals run one at a time, and each scans the run's waiters afresh, so each cleanup in progress at retirement removes the waiters present at its own scan, including one whose creation completed during an earlier removal, if it finishes within the budget. A cleanup that first starts after retirement holds the run open only if it starts while a cleanup in progress at retirement is still running; the run then waits for its scan too, within the same budget. A waiter whose creation completes after the last scan is not removed. A remote removal that a cleanup stopped waiting for, at retirement or on cancellation, can still run alongside or after the local removal, and can finish after the run closed, so a waiter can receive more than one removal request. Removal deletes a waiter by its ID, so a repeated request deletes nothing more and leaves other runs' waiters in place. On a worker without the fence, the run does not wait for session cleanup at restart. MQTT subscriptions live in the memory of the worker process that registered them, and cleanup removes only those held by the worker that runs it.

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

See [Choose how a child outlives its parent](#choose-how-a-child-outlives-its-parent) for how `detached` and `parent_close_policy` combine.

### `childworkflow.ParentClosePolicy`

These constants use Temporal's enum names and numeric values.

| Constant | Effect when the parent closes |
|---|---|
| `TERMINATE` | Terminate the child. |
| `ABANDON` | Leave the child running. This is the default. |
| `REQUEST_CANCEL` | Request cancellation of the child, allowing it to handle the request. |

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

## Worker and upgrade details

These details matter to operators of workers and to anyone reading workflow histories. Script authors do not need them.

### Child cancellation requests

- The worker sends a canceled parent's requests to its attached children in a local activity, which needs no free slot under the pending-activity limit. History records no child list. On failure it records only how many requests failed out of how many.
- Each request names the child's first run, so it follows the child across continue-as-new but never reaches another workflow that reused the ID.
- The one-minute limit applies per workflow task, not wall-clock time. If the task fails or times out before recording the attempt, for example because new events arrived during a slow attempt, a later task runs it again. Children can then get the request more than once, which is harmless because cancellation is idempotent, and the parent can stay open longer than a minute.

### Session cleanup

Session cleanup in a canceled or retired run records only a waiter count or a short error in history.

### Command fence

On a worker that installs the command fence (the maestro worker and the script replayers do; see `temporalutil.CommandFenceInterceptor`), a native call already running at retirement, such as `bcm.get_server_status` waiting on a feature flag, starts no activity, local activity or child workflow, and sends no signal or cancellation request to another workflow, such as a rate limiter request, whether through module helpers or the Temporal SDK. Only trusted cleanup runs: an operation's own cleanup after cancellation, such as stopping an SSH command, and the session and child cleanup described above. The run may still record bookkeeping such as version markers.

A custom worker without the fence keeps the earlier behavior. Every worker and replayer that replays histories recorded with the fence must install it, last among its interceptors.

### Runs started by an earlier release

A run started by an earlier release adopts this behavior at its first close or restart decision: when it is canceled and its script returns, when it accepts a restart, or when it finishes a skip-indexing run. Session cleanup, such as removing a canceled call's waiter, is not such a decision.

A fenced retirement runs local cleanup without consulting the cleanup version. Otherwise all session cleaners share one version, `closing-run-cleanup-local-activity`. A closing run decides it independently of the close-lifecycle version, `script-workflow-close-lifecycle`.

These versions are recorded only when their case arises:

- `script-workflow-restart-cancel-cleanup`: decided when any retired run closes, canceled or not. The run waits again, within the remaining 10-minute budget, for tracked operations canceled during finalization. Histories without it skipped that wait.
- `interrupt-attached-child-start-on-cancel` version 2: an attached launch whose child start and parent cancellation arrive in the same workflow task returns the cancellation error. Version 1 treats that tie as a start; without the marker, the launch waits for the start. Uninterrupted launches record no marker.

A history recorded before `script-workflow-close-lifecycle` replays as recorded: a run that accepted a restart-with-latest command continued as new without retirement, even after cancellation, and a skip-indexing completion was recorded with a remote activity.

## Go implementation

The module is implemented in `modules/childworkflows/module.go`. It delegates to `core.Maestro.ExecuteChildWorkflow()` which handles script loading, validation, and Temporal child workflow execution. The `ChildWorkflowHandle` implements `patterns.EventSourceProvider` so it works with `patterns.select()`.

## Examples

See `examples/starlark/childworkflows_nodeps/` for self-contained examples that work with local development (no external dependencies). See `examples/starlark/childworkflows/` for examples that use additional modules like BCM readiness gates.
