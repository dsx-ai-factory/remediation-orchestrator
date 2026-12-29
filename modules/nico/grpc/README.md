# Generated NICo gRPC bindings

`nico.grpc` turns the unary methods in `forge.Forge` into Starlark functions and
Temporal activities. Streaming RPCs are excluded because an activity needs a
single call/result boundary. The catalog matches the pinned Core protobuf
dependency, currently `infra-controller` revision `4b53b3ee95c8`; a server that
lacks a generated RPC returns gRPC `Unimplemented`.

`gen/` owns the generated method catalog and message wrappers. `bindings/` owns
protobuf constructors and Starlark values; this package connects them to activities
and the configured NICo clients. The generated Go package is named `nicogrpcgen`
so REST and gRPC models with the same name remain distinct in Starlark type lookup.

## Configure a connection

The parent `nico` module owns data-hall connections. Generated calls use its
configured gRPC connections, including Agent routes. For direct gRPC access:

```toml
[modules.nico]
admin_grpc_authority = "nico.example.test"
admin_client_cert_path = "/run/secrets/nico-client.crt"
admin_client_key_path = "/run/secrets/nico-client.key"
admin_root_ca_path = "/run/secrets/nico-ca.crt"
request_timeout = "30s"

[[modules.nico.data_halls]]
cluster = "forge-site"
admin_grpc_addr = "nico.example.test:443"
```

`nico.grpc` is exposed when a data hall has a gRPC connection. Connections open
lazily, and each TLS handshake reads the certificate and key again so reconnects
use rotated credentials. Legacy `nico` functions remain available; REST-backed
functions still require a REST connection.

With one hall, `data_hall` may be omitted; otherwise pass its configured `cluster`
name. Calls to a hall without gRPC fail rather than selecting another connection.
A direct gRPC route is enabled by `admin_grpc_addr`; shared admin TLS settings
apply only to halls that declare that endpoint. A hall can enable REST, gRPC, or
both. Use `nico.get_data_hall_contexts()` to inspect each hall's configured APIs;
its `preferred_api` selects REST when both are enabled.

The shared `request_timeout` bounds REST and generated gRPC requests. With gRPC
enabled, it must be positive and shorter than the one-minute activity limit; its
default is thirty seconds. Calls make one attempt unless a retry policy is passed.

## Call from Starlark

Each RPC requires its generated request object, including RPCs with no input
fields. Responses are typed objects with protobuf field names:

```python
build = nico.grpc.version(request=nico.grpc.VersionRequest())
print(build.build_version)

machines = nico.grpc.find_machine_ids(
    request=nico.grpc.MachineSearchConfig(
        include_dpus=True,
        rack_id=nico.grpc.RackId(id="rack-1"),
    ),
    data_hall="forge-site",
    retry=nico.grpc.retry_policy(2),
)
for machine in machines.machine_ids:
    print(machine.id)
```

Opt into retries only for operations that are safe to repeat.
`nico.grpc.retry_until_timeout` removes the attempt limit while retaining the
overall activity timeout.

Constructor fields are optional. Omitted scalars use protobuf defaults;
`None` leaves presence-aware fields unset. For a `oneof`, supply at most one
alternative; an explicit empty string, `False`, or zero still selects it. Messages
and their containers are read-only. Enums accept names or integers, integer fields
retain 64-bit precision, and byte fields use Starlark bytes such as `b"data"`.
Known enum values return names; unknown values remain integers.

Use `help(nico.grpc.MachineSearchConfig)` or REPL autocomplete for constructor
parameters, types, and protobuf documentation. Completion pages keep the full
catalog within Temporal's per-query response limit.

For credential-bearing request strings, use `{secret:NAME}`, including inside
nested messages or lists. Temporal records the placeholder; the activity resolves
it through the secret manager immediately before protobuf conversion. The activity
removes matching response fields before returning the result to Temporal. See
[NICo response redaction](../README.md#response-redaction).

## Regeneration

Build `tools/nico/nico-grpc-gen` with Bazel, then run it through Buf
against the matching `rest-api/proto/core/src/v1` directory from
`infra-controller`:

```shell
bazel build //tools/nico/nico-grpc-gen:protoc-gen-maestro-grpc
EXECUTION_ROOT="$(bazel info execution_root)"
GENERATOR_OUTPUT="$(bazel cquery --output=files //tools/nico/nico-grpc-gen:protoc-gen-maestro-grpc)"
GENERATOR="${EXECUTION_ROOT}/${GENERATOR_OUTPUT}"
buf generate /path/to/infra-controller/rest-api/proto/core/src/v1 --template \
  "{\"version\":\"v2\",\"plugins\":[{\"local\":\"${GENERATOR}\",\"out\":\"remediation-orchestrator/modules/nico/grpc/gen\",\"opt\":[\"package=nicogrpcgen\",\"output_import_path=github.com/dsx-ai-factory/remediation-orchestrator/modules/nico/grpc/gen\",\"client_import_path=github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1\",\"service=forge.Forge\",\"source_revision=REVISION\",\"filename=methods_generated.go\",\"documentation_overrides=remediation-orchestrator/modules/nico/grpc/documentation_overrides.json\"]}]}"
```

Replace `REVISION` with the immutable source revision. Buf is the
only host tool required by this command; Bazel supplies the Go toolchain and
builds the plugin.

Run the command from the repository root. `documentation_overrides.json`
rewords a timestamp comment that triggers a guardword false positive and
omits a deployment-specific NTP hostname from public help. These module-owned
overrides change documentation only, not the protobuf schema or behavior.

Update the `infra-controller/rest-api` Go dependency and `source_revision`
together. Review the generated method count, skipped streams, and protobuf
breaking-change report before committing an updated catalog.
