# Generated NICo REST bindings

`nico.rest` exposes the operations, models, and documentation from NICo's pinned
OpenAPI schema. It uses the existing data-hall connections for direct and
Agent-routed access. Each operation accepts `data_hall` to select a connection,
following `nico.grpc`; it can be omitted when exactly one connection is configured.

Each operation also accepts a generated request object. Request bodies use their
corresponding model constructors. Fields retain the OpenAPI names; optional fields
can be omitted, while explicit `None` sends JSON null where supported. Responses
expose typed `.data` and `.status_code` attributes.

Pagination uses the native query fields in the generated request. Paginated
responses expose `.pagination` metadata, including `.has_next`. Each call retrieves
one page; the caller controls iteration. NICo site selection uses native API
parameters independently of connection routing.

The generator lives in `tools/nico/nico-rest-gen` and reads the schema embedded in
the existing pinned NICo dependency. All generated artifacts live in `gen/`;
`bindings/` handles schema validation and typed Starlark objects, while this package
handles request serialization and activities. Generated files record the API
version and schema hash. Network calls run only inside activities, and request
secret placeholders resolve there. V1 makes one activity attempt per call.
