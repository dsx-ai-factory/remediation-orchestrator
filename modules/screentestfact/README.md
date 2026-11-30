# Fact-driven screen tests

`screentestfact` submits screen test requests from Starlark workflows. It requires PostgreSQL, Temporal, and a registered workflow that runs the test.

The target workflow handles test execution. A future integration with a Screentest runner can use the launch boundary. The Screentest UI uses its direct launch path.

Enable the module in the tenant configuration. Request publication and polling are available whenever the module is loaded.

```toml
[modules.screentestfact]
```

Upload this script as `smoke.star` and run `request_smoke_test`. The example logs the node names and returns success. `request_screen_test` accepts an optional `custom_workflow_id_prefix`. Set `script_id` in the settings to pin a script revision. The `args` dictionary supplies the target workflow's keyword arguments.

```python
def run_test(nodes):
    """Log the requested nodes for the demo.

    Args:
        nodes: list[string], Requested node names.

    Returns:
        bool: The demo result.
    """
    print("Smoke test for " + ", ".join(nodes))
    return True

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
        string: ID of the launched test workflow.
    """
    return screentestfact.start_requested_screen_test(fact["system_key"])

register_workflow(run_test)
register_workflow(request_smoke_test)
launch = register_workflow(launch_requested_test)
screentestfact.on_fact("launch", launch, "screentestfact", screentestfact.facts.requested)
```

Run `request_smoke_test` once. It returns the saved request UUID. On the next poll (once a minute), the fact starts `launch_requested_test`, which launches `run_test` with the saved arguments. The test logs `Smoke test for node-001` and returns `True`. The callback returns the launched workflow ID so you can find that run.

`request_screen_test` saves the request and publishes its fact. If publication fails, it returns an error and the request row stays in PostgreSQL. Polling only reads published facts.

The callback receives a dictionary with `source`, `name`, `system_key`, `observed_at`, and `properties`. Each property maps to a list of values. `start_requested_screen_test` uses the request ID in `system_key` to load the saved options for the callback's tenant.
