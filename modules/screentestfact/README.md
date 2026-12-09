# Fact-driven screen tests

`screentestfact` submits screen test requests from Starlark workflows. It requires PostgreSQL, Temporal, and a registered test workflow.

Enable the module in the tenant configuration. Request publication and polling are available whenever the module is loaded.

```toml
[modules.screentestfact]
```

Upload this script as `smoke.star` and run `request_smoke_test`. The `args` dictionary supplies the test workflow's keyword arguments. To pin a script revision, set `script_id` in the options. You can also pass an optional `custom_workflow_id_prefix` to `request_screen_test`.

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
        "args": {"nodes": ["node-001"]},
    })

def launch_requested_test(fact):
    """Start a requested screen test.

    Args:
        fact: dict[string:any], Matched fact and its properties.

    Returns:
        string: ID of the workflow that runs and tracks the test.
    """
    return screentestfact.start_requested_screen_test(fact["system_key"])

register_workflow(run_test)
register_workflow(request_smoke_test)
launch = register_workflow(launch_requested_test)
screentestfact.on_fact("launch", launch, "screentestfact", screentestfact.facts.requested)
```

`request_smoke_test` returns the request UUID. On the next poll, `launch_requested_test` starts the wrapper workflow and returns its ID. The wrapper launches `run_test` once with the saved arguments and records its outcome. The example logs `Smoke test for node-001` and stores `{"passed": true, "nodes": ["node-001"]}`.

`request_screen_test` saves the test settings in `screentestfact_requests` and publishes the request fact. If publication fails, the helper returns an error. The request stays in PostgreSQL and no run is created.

The callback receives a dictionary with `source`, `name`, `system_key`, `observed_at`, and `properties`. Each property maps to a list of values. `start_requested_screen_test` uses the request ID in `system_key` to load the saved options for the callback's tenant.

## Check a run

When the callback accepts the request, it creates a row in `screentestfact_runs` with its own UUID (`id`) and creation time. The run links to the saved request by tenant and request ID. Repeated launch attempts use the same wrapper workflow ID and reuse that run.

The run stores the resolved script ID, `workflow_id` and `run_id` for the wrapper, and `test_workflow_id` and `test_run_id` for the test. The `callback_workflow_id` links to the triggering fact through `orchestration_runs`.

The run stays `NOT_STARTED` until the wrapper begins processing the request and sets it to `RUNNING`. If the wrapper cannot start, the callback reports the launch error and the run stays `NOT_STARTED`.

The run records start and completion times, the test's return value as JSON, and any execution error. A normal return sets `COMPLETED`, even when the return value is `False`. An execution error sets `FAILED`, and cancellation sets `CANCELED`. The test workflow defines what its return value means.

```sql
SELECT id, request_id, status, test_workflow_id, test_run_id, outcome, error
FROM screentestfact_runs
WHERE request_id = '<request-uuid>' AND tenant_uuid = '<tenant-uuid>';
```
