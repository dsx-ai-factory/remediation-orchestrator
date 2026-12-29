# Generated NICo REST bindings

`nico.rest` exposes the operations and models from NICo's pinned OpenAPI schema
as Starlark functions and Temporal activities. `gen/` owns the generated catalog
and types; `bindings/` owns schema validation and typed Starlark values; this
package connects them to activities and the parent `nico` module's clients.

## Configure a connection

Configure direct REST access in the parent module. The deployment must mount the
SSA client secret at the configured path:

```toml
[modules.nico]
org = "example-org"
ssa_token_url = "https://auth.example.test/token"
client_id = "maestro"
client_secret_path = "/run/secrets/nico-client-secret"
request_timeout = "30s"

[[modules.nico.data_halls]]
cluster = "hall-one"
rest_base_url = "https://nico.example.test"
```

The client adds `/v2/org/<org>/` to `rest_base_url` and obtains bearer tokens through
the SSA client-credentials grant. The default scope is `carbide`. Set exactly one of
`client_secret_path` and `client_secret`; the file is reread on each token mint so
rotated credentials can be used without restarting Maestro. REST is enabled for
each hall with a REST route. A hall with only a gRPC route needs no REST credentials.

Add another `[[modules.nico.data_halls]]` entry for each connection. The configured
`cluster` is the value scripts pass as `data_hall`; it can be omitted when exactly
one connection exists. `nico.get_data_hall_contexts()` describes the configured halls.
A NICo API parameter such as `siteId` filters the selected connection's request;
it does not select a different connection or aggregate independent NICo instances.

Agent-routed halls use the parent module's `agent_rest_url` or `agent_call_home`
configuration instead of a direct REST endpoint. In call-home mode, the Agent's
`--site-id` flag and the final path component of its client certificate identity
must match the configured `cluster`. The Agent owns its local NICo credentials;
scripts use the same generated functions and `data_hall` argument.

`nico.get_data_hall_contexts()` returns read-only `DataHallContext` objects with
`name`, `rest_enabled`, `grpc_enabled`, and `preferred_api`. These reflect
configured routes, not endpoint health, and are recorded for workflow replay.
`preferred_api` is `"rest"` when REST is enabled and `"grpc"` otherwise. Discovery
makes no network requests.

Direct REST-only and gRPC-only halls can coexist in one module. The former
declares `rest_base_url`; the latter declares `admin_grpc_addr` and its TLS settings.
A hall can declare both. At least one route is required for every hall.

## Call from Starlark

Call operations from a workflow function or the REPL. Each operation requires its
generated request object, including operations with no required fields. Responses
expose typed `.data` and `.status_code` attributes:

```python
response = nico.rest.get_machine(
    request=nico.rest.GetMachineRequest(machineId="machine-1"),
    data_hall="hall-one",
)
print(response.data.id, response.status_code)
```

For operations with a body, place the corresponding model in the request's `body`
field. For example, construct an update request as follows:

```python
request = nico.rest.UpdateMachineRequest(
    machineId="machine-1",
    body=nico.rest.MachineUpdateRequest(maintenanceMessage="scheduled maintenance"),
)
```

Pass that request to `nico.rest.update_machine` with the same `data_hall` that
owns the machine. Fields retain their OpenAPI names. Omitted optional fields are
absent from JSON; explicit `None` sends null where the schema allows it. Typed
objects and their Starlark containers are read-only, and integer fields retain
64-bit precision. Use `help(nico.rest.GetMachineRequest)` and
`help(nico.rest.get_machine)` for available fields, types, and operation details.

Calls make one attempt by default. For operations that are safe to repeat, pass
`retry=nico.rest.retry_policy(2)`. REST accepts the same policies as `nico.grpc`,
including `no_retry` and `retry_until_timeout`; the latter removes the attempt
limit while retaining the overall activity timeout.

Use `{secret:NAME}` in credential-bearing request strings, including nested bodies
or lists. Temporal records the placeholder, and the activity resolves it through
the secret manager before sending the HTTP request. The activity removes
matching response fields before returning the result to Temporal. See
[NICo response redaction](../README.md#response-redaction).

## Retrieve paginated results

Pagination inputs are native request fields: `pageNumber`, `pageSize`, and
`orderBy`. Each call retrieves one page. NICo returns metadata in `X-Pagination`,
which the binding exposes as `.pagination` with `page_number`, `page_size`,
`total`, `order_by`, and `has_next` attributes.

Create a new request for each page so the original request remains unchanged.
Derive iteration bounds from NICo's reported total rather than a fixed page count:

```python
def get_machine_page(data_hall, page_number):
    return nico.rest.get_all_machine(
        data_hall=data_hall,
        request=nico.rest.GetAllMachineRequest(
            pageNumber=page_number,
            pageSize=100,
            orderBy="ID_ASC",
        ),
    )

def list_machines(data_hall):
    page = get_machine_page(data_hall, 1)
    machines = list(page.data)
    total_pages = (page.pagination.total + page.pagination.page_size - 1) // page.pagination.page_size

    for page_number in range(page.pagination.page_number + 1, total_pages + 1):
        if not page.pagination.has_next:
            break

        page = get_machine_page(data_hall, page_number)
        machines.extend(page.data)

    return machines

def list_machine_ids_by_data_hall():
    result = {}
    for data_hall in nico.get_data_hall_contexts():
        if data_hall.rest_enabled:
            result[data_hall.name] = [machine.id for machine in list_machines(data_hall.name)]

    return result
```

The [workflow fixture](testdata/module_workflow.star) exercises this pattern across
multiple data halls and routes an update back to the hall that owns its machine.

## Regenerate the bindings

The generator reads the OpenAPI schema embedded in the pinned
`infra-controller/rest-api` Go dependency. Update that dependency when selecting a
newer API; an installed NICo server does not change the generated catalog.

From the source monorepo root, run:

```shell
bazel run //tools/nico/nico-rest-gen -- \
  -output "$PWD/remediation-orchestrator/modules/nico/rest/gen" \
  -package gen \
  -module github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/rest/gen
```

This writes the catalog, Go types, and Bazel target into `gen/`. The API version and
schema hash identify the input used for generation. Review the generated changes
together with the dependency update; a server running an older API may reject
newer operations or fields. Generator options are described in
`tools/nico/nico-rest-gen/README.md`.
