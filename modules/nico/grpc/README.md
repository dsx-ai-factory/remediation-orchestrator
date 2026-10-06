# Generated NICo gRPC bindings

`nico.grpc` exposes every method in the generated `forge.Forge` service that
takes one request and returns one response. Each method becomes a Temporal
activity and a Starlark function. The bindings come from the Core gRPC schema;
there is no hand-written function list.

The checked-in catalog targets `infra-controller` revision
`4b53b3ee95c8`, matching Remediation Orchestrator's existing Core protobuf dependency. Older
NICo deployments can use the same bindings when they remain protobuf wire
compatible. Calling an RPC that the server does not implement returns the
normal gRPC `Unimplemented` error.

## Configuration

```toml
[modules.nico]
disable_nico_rest = true
admin_grpc_authority = "nico.example.test"
admin_client_cert_path = "/run/secrets/nico-client.crt"
admin_client_key_path = "/run/secrets/nico-client.key"
admin_root_ca_path = "/run/secrets/nico-ca.crt"
request_timeout = "30s"

[[modules.nico.data_halls]]
cluster = "forge-site"
admin_grpc_addr = "nico.example.test:443"
```

`nico.grpc` uses the same per-data-hall gRPC connections as the existing
`nico.admin_*` functions, whether they connect directly to NICo or through an
Agent. It is exposed when at least one data hall has a gRPC connection
configured. A connection is initialized lazily when an RPC targets that hall.
The client certificate and key are read during each TLS handshake so rotated
credentials are used when gRPC reconnects.

With one data hall, `data_hall` may be omitted. With multiple data halls, pass
the configured `cluster` name explicitly. The existing `nico` bindings remain
available, but REST-backed calls require a REST connection. When no gRPC
connection is configured, `nico.grpc` is not exposed. Mixed configurations are
allowed: a call targeting a REST-only data hall fails rather than using another
hall's gRPC connection. To mix direct admin gRPC and REST-only halls, configure
admin TLS fields on each gRPC-enabled hall rather than at the top level; shared
admin TLS fields are inherited by every non-Agent hall, which then requires an
`admin_grpc_addr`.

The shared `request_timeout` applies to REST and generated gRPC calls. When
gRPC is enabled, it must be positive and shorter than the one-minute activity
start-to-close timeout; its default is 30 seconds.

## Starlark

### Message constructors

The generated message types expose protobuf fields as attributes:

```python
request = nico.grpc.MachineSearchConfig(
    include_dpus=True,
    rack_id=nico.grpc.RackId(id="rack-1"),
)
print(request.rack_id.id)
help(nico.grpc.MachineSearchConfig)
```

REPL help lists constructor names but omits their field parameters, detailed
protobuf comments, and model field listings to keep autocomplete payloads small.
Constructors still accept all fields, and message objects expose them as typed
attributes. See the [NICo documentation](https://docs.nvidia.com/infra-controller/documentation/overview/what-is-nico)
and the protobuf schema for API details.

All constructor fields are optional. Omitted scalar fields use protobuf
defaults; omitted presence-aware fields are `None`. For a `oneof`, supply at
most one alternative. An explicit empty string, `False`, or zero still counts
as a supplied value. Protobuf decoding rejects incompatible values and
conflicting alternatives. Messages and their containers are read-only.

### RPC calls

Each RPC name is converted to snake case. Its `request` argument is required
and must be the corresponding generated message, even when no fields are
needed. Dictionaries, `None`, and other message types are rejected. Responses
are generated objects whose fields can be accessed as attributes:

```python
build = nico.grpc.version(request=nico.grpc.VersionRequest())
print(build.build_version)

# Equivalent when naming the configured data hall explicitly:
build = nico.grpc.version(
    request=nico.grpc.VersionRequest(),
    data_hall="forge-site",
)

machines = nico.grpc.find_machine_ids(
    request=nico.grpc.MachineSearchConfig(include_dpus=True),
)
for machine in machines.machine_ids:
    print(machine.id)
```

Generated calls make one attempt by default. For an operation that is safe to
retry, callers can opt in with `retry=nico.grpc.retry_policy(2)`. The
`nico.grpc.retry_until_timeout` policy removes the attempt limit, while the
activity timeout still bounds retries.

Enums accept their protobuf names or integer values. Known enum values are
returned as names; unknown values remain integers. Integer fields, including
64-bit values, use Starlark integers. Byte fields use Starlark bytes, such as
`b"data"`. Protobuf JSON encoding is handled internally.

For a string request field containing a credential, use `{secret:NAME}` in
place of the value, including inside nested messages or lists. The request
recorded in Temporal history contains the placeholder, not the resolved
secret. The activity resolves it through Remediation Orchestrator's secret manager immediately
before protobuf conversion. Activity responses are recorded normally,
including any credentials returned by the server.

Streaming RPCs are listed in `generatedSkippedStreamingMethods` and are not
registered as activities because a long-lived bidirectional stream does not
fit the activity call/result model.

## Regeneration

Build `tools/protoc-gen-maestro-grpc` with Bazel, then run it through Buf
against the matching `rest-api/proto/core/src/v1` directory from
`infra-controller`:

```shell
bazel build //tools/protoc-gen-maestro-grpc:protoc-gen-maestro-grpc
EXECUTION_ROOT="$(bazel info execution_root)"
GENERATOR_OUTPUT="$(bazel cquery --output=files //tools/protoc-gen-maestro-grpc:protoc-gen-maestro-grpc)"
GENERATOR="${EXECUTION_ROOT}/${GENERATOR_OUTPUT}"
buf generate /path/to/infra-controller/rest-api/proto/core/src/v1 --template \
  "{\"version\":\"v2\",\"plugins\":[{\"local\":\"${GENERATOR}\",\"out\":\"modules/nico/grpc\",\"opt\":[\"package=nicogrpc\",\"output_import_path=MODULE_IMPORT_PATH/modules/nico/grpc\",\"client_import_path=github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1\",\"service=forge.Forge\",\"source_revision=REVISION\",\"filename=methods_generated.go\",\"documentation_overrides=modules/nico/grpc/documentation_overrides.json\"]}]}"
```

Replace `MODULE_IMPORT_PATH` with the module path declared in this repository's
`go.mod`, and replace `REVISION` with the immutable source revision. Buf is the
only host tool required by this command; Bazel supplies the Go toolchain and
builds the plugin.

Run the command from the repository root. `documentation_overrides.json`
rewords a timestamp comment that triggers a guardword false positive and
omits a deployment-specific NTP hostname from public help. These module-owned
overrides change documentation only, not the protobuf schema or behavior.

Update the `infra-controller/rest-api` Go dependency and `source_revision`
together. Review the generated method count, skipped streams, and protobuf
breaking-change report before committing an updated catalog.
