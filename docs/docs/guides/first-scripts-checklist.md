---
sidebar_position: 3
description: Write and run your first Remediation Orchestrator script
---

# Your First Script

This guide picks up where the
[deployment checklist](./deployment-checklist.md) ends: a running, protected
Remediation Orchestrator deployment with an empty workflow list. It covers what a script is, how to write
one, and how to get it running.

A base Remediation Orchestrator deployment serves and runs scripts on its own — the Temporal worker runs
in-process, so no separate worker deployment is needed.

## Prerequisites

- A running Remediation Orchestrator instance and its external base URL.
- An identity with the `script:write` and `workflow:operate` scopes. The
  bootstrap `admin` already has these; role mapping for operators and
  viewers is separate.

Scripts are pushed over HTTP, not mounted from disk. There is no filesystem
drop folder.

## 1. Write your first script

A Remediation Orchestrator script is a Starlark file with one or more functions, each with a
required docstring, and a `register_workflow` call at the top level to expose
it as an endpoint.

```starlark
def greet(name):
    """Greet someone by name.

    Args:
        name: string, the name to greet

    Returns:
        string: the greeting
    """
    return "Hello, " + name + "!"

register_workflow(greet)
```

Save this as `greet.star`. The docstring is how Remediation Orchestrator maps incoming JSON
fields to function parameters and validates the return value — it is required
for any function that takes arguments or returns a value.

## 2. Push the script

A script name must end in `.star` and contain exactly one period.

```bash
curl -X POST "$MAESTRO_URL/api/v1/script/greet.star" \
  -H "Authorization: Bearer $TOKEN" \
  --data-binary @greet.star
```

**Pass condition:** `GET /api/v1/scripts` lists the uploaded script, or it
appears on the **Scripts** page in the UI.

## 3. Run it

In the UI, go to **Automation > Workflow Management**, find the `greet` row, and
click **Run Workflow**. Enter `{"name": "world"}` as the request body.

Alternatively, via curl:

```bash
curl -X POST "$MAESTRO_URL/api/v1/script/greet.star/greet" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name": "world"}'
```

Remediation Orchestrator responds immediately with a workflow ID and runs asynchronously. You
can observe the run under **Automation > Workflow Runs** in the UI, in the Temporal
UI, or by polling the API — see
[Getting results back](./script-development.md#getting-results-back).

**Pass condition:** the workflow reaches a terminal state and is observable
through the status endpoint.

---

From here, see [Writing Scripts](./script-development.md) for modules,
triggers, node inventory, and additional script patterns.
