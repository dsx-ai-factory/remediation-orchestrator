# NICo

The `nico` module lets Starlark workflows call NICo through Temporal activities.
Each data hall can expose REST, gRPC or both. The transport guides cover
connection settings, Starlark usage and binding regeneration.

- [REST bindings](rest/README.md) expose operations from the NICo OpenAPI schema.
- [gRPC bindings](grpc/README.md) expose unary methods from the Forge service.

## Data halls

Configure shared settings under `[modules.nico]` and add a
`[[modules.nico.data_halls]]` entry for each hall. Pass its `cluster` name as
`data_hall` when calling a binding. You can omit it when only one hall is
configured. Use `nico.get_data_hall_contexts()` to inspect the available routes
without contacting NICo.

Both transports use `request_timeout`, which defaults to 30 seconds. For
credential-bearing request strings, use `{secret:NAME}` so Temporal records
the placeholder and the activity resolves the secret.

## Response redaction

Generated REST and gRPC activities omit matching fields before Temporal records
the result. The same rules apply to all data halls, including nested objects
and list elements. REST omits the JSON property. A cleared protobuf field reads
as absent or its protobuf default.

Omitting `[modules.nico.redaction]` or its `fields` setting uses these defaults.

```toml
[modules.nico.redaction]
fields = [
    "*_password",
    "*_private_key",
    "access_token",
    "api_key",
    "auth_token",
    "client_secret",
    "image_auth_token",
    "password",
    "private_key",
    "refresh_token",
    "registration_token",
    "session_token",
]
```

BMC usernames remain visible by default. To hide them, add `bmc_username` and
`default_bmc_username` to the list above.

**Setting `fields` replaces the entire list.** Keep every rule you still need.
Setting `fields = []` disables field redaction for all data halls. Credentials
left in responses can reach Starlark and persist in Temporal history.

Only global rules can use a wildcard, and only as a leading `*_`. Dots separate
parts of a qualified name. Digits stay attached to the preceding word.

- `bmc_password` matches `BMCPassword`, `bmcPassword` and `bmc-password`.
- `*_password` matches a suffix at a word boundary. Use `password` for the
  standalone field.
- `ExpectedMachine.chassis_serial_number` matches the declaring type at any
  depth in either transport when the schema names agree.
- `forge.ExpectedMachine.chassis_serial_number` targets that specific gRPC type.

Global rules also cover undocumented JSON properties. Field matching cannot
detect secrets embedded in arbitrary strings or label values. The policy leaves
existing histories, activity inputs and legacy NICo functions unchanged.
Even with field redaction disabled, the activities suppress unexpected HTTP
error bodies and raw gRPC error messages.
