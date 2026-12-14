# Fact-driven screen tests

`screentestfact` starts and tracks tests from fact callbacks. It requires PostgreSQL, Temporal, and a registered Starlark workflow that performs the test.

Saved requests are optional. A callback can choose test settings directly from a provider observation, accept it, and start a test.

Enable the module in the tenant configuration. Request publication and polling are available whenever the module is loaded.

```toml
[modules.screentestfact]
```

## Start from a provider fact

Register a fact selector from a loaded provider. The callback decides whether the observation needs testing and supplies the test settings directly to `start_screen_test`.

The required launch arguments are `script_name`, `workflow_name`, and `context`. `launch_args` defaults to `{}` and is passed to the test workflow unchanged. `custom_workflow_id_prefix` defaults to `""`. The latest script revision is selected when the test starts and recorded internally; retries keep that revision. Caller attribution is derived from the propagated user or workflow identity.

This example uses an illustrative provider named `inventory` exposing `inventory.facts.health`, with a `health` property containing values such as `FAILED`. Replace these with your provider's selector and properties. It assumes `diagnostics.star` contains a registered `check_provider_record(source, system_key)` workflow that performs the test.

```python
def consider_test(fact):
    """Decide whether a provider observation needs testing.

    Args:
        fact: dict[string:any], The triggering observation.

    Returns:
        any: Workflow ID if started, or None if skipped.
    """
    if "FAILED" not in fact["properties"].get("health", []):
        screentestfact.skip(context=fact, reason="Observation does not need testing")
        return

    screentestfact.accept(context=fact, reason="Investigate failed health")
    return screentestfact.start_screen_test(
        script_name="diagnostics.star",
        workflow_name="check_provider_record",
        context=fact,
        launch_args={
            "source": fact["source"],
            "system_key": fact["system_key"],
        },
    )

handler = register_workflow(consider_test)
screentestfact.on_fact(
    "provider_health", handler, "inventory", inventory.facts.health,
)
```

This path creates a test run without saving or looking up a request. The test workflow resolves the provider's `source` and `system_key` to the resources it needs to test. Register additional fact selectors with `on_fact` to consider other observations.

## Optional: save and publish a request

Use a saved request when you want to record test settings before the callback runs. `request_screen_test` saves those settings and publishes a `requested` fact; the callback can retrieve them with `get_request` before deciding whether to start the test.

Upload this script as `smoke.star` and run `request_smoke_test`. It saves the test settings and publishes a request fact.

```python
def run_test(nodes):
    """Log the requested nodes for the smoke test.

    Args:
        nodes: list[string], Requested node names.

    Returns:
        dict: The smoke test outcome.
    """
    print("Smoke test for " + ", ".join(nodes))
    return {"passed": True, "nodes": nodes}

def request_smoke_test():
    """Submit a smoke test request.

    Returns:
        string: The saved request ID.
    """
    return screentestfact.request_screen_test({
        "script_name": "smoke.star",
        "workflow_name": "run_test",
        "launch_args": {"nodes": ["node-001"]},
    })

def launch_requested_test(fact):
    """Start a requested screen test.

    Args:
        fact: dict[string:any], Matched fact and its properties.

    Returns:
        any: Workflow ID if started, or None if skipped.
    """
    request = screentestfact.get_request(fact["system_key"])
    if request == None:
        screentestfact.skip(context=fact, reason="Saved request was not found")
        return
    screentestfact.accept(context=fact, reason="Saved smoke test request found")
    return screentestfact.start_screen_test(context=fact, **request["settings"])

register_workflow(run_test)
register_workflow(request_smoke_test)
launch = register_workflow(launch_requested_test)
screentestfact.on_fact("launch", launch, "screentestfact", screentestfact.facts.requested)
```

`request_smoke_test` returns the request UUID. On the next poll, `launch_requested_test` looks up the request, accepts it, and starts the wrapper workflow. The wrapper calls `run_test` with the saved keyword arguments and records its outcome. The example logs `Smoke test for node-001` and stores `{"passed": true, "nodes": ["node-001"]}`.

`request_screen_test(options, custom_workflow_id_prefix="")` saves the options in `screentestfact_requests` and publishes a request fact. A publication failure returns an error and leaves the saved request without a test run.

`get_request(request_id)` returns `None` when the request is missing from the current tenant. Otherwise it returns `request_id`, `created_at`, `fact_published_at`, and a flat `settings` dictionary. The settings use the same names as `start_screen_test`: `script_name`, `workflow_name`, `launch_args`, and `custom_workflow_id_prefix`. Expand them with `**request["settings"]` to launch the test. Request IDs belong to these convenience helpers; the launcher takes its test arguments directly.

## Decide whether to run a test

The callback receives `fact`, a dictionary with `source`, `name`, `system_key`, `observed_at`, and `properties`. Each property maps to a list of values. Pass this dictionary as `context` to `accept`, `skip`, and `start_screen_test`. Decisions and launches identify the current callback through its Temporal workflow execution. Editing the dictionary does not change which callback receives the decision.

Use `accept` with a reason before calling `start_screen_test`, which returns the wrapper workflow ID. Use `skip` with a reason to end the callback without a test run. Both decisions use the shared controller's `SetIngestionDecision` helper. If the callback ends before making a decision, orchestration records an ingestion failure. If the decision deadline expires first, orchestration records a timeout.

## Check a run

Each `start_screen_test` call creates a row in `screentestfact_runs` with its own UUID (`id`), creation time, and a snapshot of the launch settings. One accepted callback can start multiple tests, including tests with identical settings. Temporal retries of an individual launch reuse that launch's run and wrapper workflow ID.

The run stores the resolved script ID, `workflow_id` and `run_id` for the wrapper, and `test_workflow_id` and `test_run_id` for the test. The `callback_workflow_id` links to the triggering fact through `orchestration_runs`.

The run stays `NOT_STARTED` until the wrapper begins processing it and sets it to `RUNNING`. If the wrapper cannot start, the callback reports the launch error and the run stays `NOT_STARTED`.

The run records start and completion times, the test's return value as JSON, and any execution error. A normal return sets `COMPLETED`, even when the return value is `False`. An execution error sets `FAILED`, and cancellation sets `CANCELED`. The test workflow defines what its return value means.

```sql
SELECT id, callback_workflow_id, status, test_workflow_id, test_run_id, outcome, error
FROM screentestfact_runs
WHERE tenant_uuid = '<tenant-uuid>'
ORDER BY created_at DESC
LIMIT 20;
```

Filter by `id` or `callback_workflow_id` to find a particular run. Its origin is the triggering fact recorded in `orchestration_runs`; when that fact is `requested`, its system key identifies the saved request.
