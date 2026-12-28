# NICo admin gRPC module

`nicoadmin` exposes the generated unary NICo gRPC catalog directly as
`nicoadmin.<method>`. It is opt-in and independent of `nico`; enabling it does not
remove or change `nico.grpc` or the REST APIs. It is intended for deployments
that require direct access to NICo's administrative gRPC interface.

## Configuration

```toml
[modules.nicoadmin]
admin_grpc_authority = "nico.example.test"
admin_client_cert_path = "/run/secrets/nico-client.crt"
admin_client_key_path = "/run/secrets/nico-client.key"
admin_root_ca_path = "/run/secrets/nico-ca.crt"
request_timeout = "30s"

[[modules.nicoadmin.data_halls]]
cluster = "hall-one"
admin_grpc_addr = "nico.example.test:443"
```

These direct-gRPC field names match `nico`. Each data hall can override the four
shared `admin_*` TLS settings. Connections open only inside activities. Client
certificates and keys are re-read on each TLS handshake. The root CA is read when
the connection is first created.

Only direct admin mTLS connections are supported. Agent ingress, Agent call-home,
REST, and SSA settings are not part of this module's configuration. Every hall
must have an admin endpoint and effective TLS settings. Without a
`[modules.nicoadmin]` table, the module is not loaded.

## Starlark

```python
build = nicoadmin.version(request=nicoadmin.VersionRequest())
print(build.build_version)

machines = nicoadmin.find_machine_ids(
    request=nicoadmin.MachineSearchConfig(
        include_dpus=True,
        rack_id=nicoadmin.RackId(id="rack-1"),
    ),
    data_hall="hall-one",
    retry=nicoadmin.retry_policy(2),
)
```

With one hall, `data_hall` can be omitted. Otherwise it must identify a configured
`cluster`. Unknown halls fail before scheduling an activity. Existing scripts
can continue taking hall names from `nico.get_data_hall_contexts()` when the two
modules use matching cluster names. `nicoadmin` does not expose hall contexts.

Each generated unary RPC and its reachable message constructors are available at
the module's top level. Streaming RPCs and the hand-written `nico` convenience
functions are not exposed. Activities are named `nicoadmin/<method>`, separate
from `nico/grpc/<method>`.

The module shares the [generated bindings](../nico/grpc/README.md), including
protobuf field presence, typed messages, request secret placeholders, and retry
policies. Constructors are called through `nicoadmin`, but message types retain
their canonical `nico.grpc.*` names and Go identities, including when both
modules are loaded. No generated code is copied. Update the shared catalog in
`modules/nico/grpc/gen` when updating the pinned protobuf schema.

Calls make one attempt unless an explicit retry policy is provided. Retry only
operations that are safe to repeat. `request_timeout` defaults to thirty seconds
and must be positive and shorter than the one-minute activity limit. Returned
values are recorded in workflow history, including any credentials the server
returns.
