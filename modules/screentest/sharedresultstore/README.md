# Publishing screen test documents

Configure `[modules.screentest.shared_result_store_publisher]` to export dispatch
and result documents. Omit the section to disable publication. The publisher
records the selected transport and destination settings per workflow execution.
Publication fails when the recorded destination is unavailable.

## Objectstore

```toml
[modules.screentest.shared_result_store_publisher]
type = "objectstore"
objectstore_module = "objectstore_results"
key_prefix = "screen-test-results/"
format = "raw"
```

Configure `[modules.objectstore_results]` separately with its bucket, backend and
credentials. The publisher uses the module's configured bucket and tenant scope;
it does not read JWTs, exchange AWS credentials or configure HTTP authentication.
Objectstore publication does not require an HTTP module. It works with the
selected objectstore backend; AWS Web Identity support is configured in that
module independently.

The publisher loads the named objectstore selected in its configuration.
Each execution records the selected module, backend, bucket, and key prefix
before publishing. The activity returns a nonretryable configuration error if
the recorded module is unavailable or its backend or bucket has changed. The
upload uses the loaded module's endpoint and credentials. Finish pending
publications before switching modules, changing the backend or bucket, or
pointing the endpoint at a different store with the same bucket name.

`key_prefix` is optional and relative to the configured bucket. Bucket URLs,
leading slashes, backslashes, empty segments and `.` / `..` segments are rejected.
The resulting object key is:

```text
<prefix>/<dispatch|result>/<SHA-256 of the original document bytes>.json
```

The hash is calculated from the original bytes, before optional envelope
wrapping. It is separate from the document's canonical JSON `content_hash`.
Identical source bytes and publication kind reuse the same key on retries;
different documents or kinds use different keys. The source is streamed into a
private temporary file inside the publishing activity, then uploaded from that
file. Temporary files are removed on success or failure. Workflow history
carries the original file reference and the destination settings.

`raw` writes the original document unchanged. `envelope` writes the same metadata
envelope used by HTTP publication, including an activity-time publication
timestamp. Repeated envelope uploads can update that timestamp at the same key.
Objectstore success means the upload completed, not that a downstream ETL job or
central result store ingested it. ETL must discover, read and ingest these objects
separately. Objectstore export does not provide the synchronous fitness-decision
API and cannot satisfy a touchless `on_pass.fitness_policy` requirement.

## Existing HTTP publication

Existing configuration remains valid. `type = "http"` is optional:

```toml
[modules.screentest.shared_result_store_publisher]
base_url = "https://ingest.example.com/documents"
auth_profile = "uploader"
format = "raw"
```

The complete posting URL is used without appending API routes. `auth_profile`
selects an existing `modules.http.auth` profile; omit it for endpoints that do not
require one. HTTP authentication and destination restrictions remain in the HTTP
module. Raw publication accepts HTTP 2xx; envelope publication requires HTTP 201
with `status: "Created"`. HTTP acceptance does not establish downstream storage.

A configured publisher must select exactly one transport. HTTP configuration
cannot include objectstore destination fields; objectstore configuration cannot
include `base_url` or `auth_profile`.
