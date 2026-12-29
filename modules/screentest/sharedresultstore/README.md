# Publishing screen test documents

Configure `[modules.screentest.shared_result_store_publisher]` to export dispatch
and result documents. Omit the section to disable publication. The publisher
records the selected transport and destination settings per workflow execution.
Publication fails when the recorded destination is unavailable.

## Tracing a dispatch

Native screen tests set `correlation_id` to
`<framework>:<cluster>:<Temporal workflow ID>` at launch. The framework comes
from the suite's `framework_name`, then the validator's registered framework,
then its workflow name. The cluster is the tenant's configured `datacenter`.
Split only at the first two colons. The remainder is the exact screen test
workflow ID, including any tenant prefix. Use it to find the run in Temporal.

Validators must copy the dispatch's `correlation_id` unchanged into every
result record. Publication rejects a mismatched record. Preserve the value
through ingestion, including for older dispatches with UUID correlation IDs.

## Objectstore

```toml
[modules.screentest.shared_result_store_publisher]
publish_uri = "s3://example-results/screen-test-results/"
s3_objectstore_module = "objectstore_results"
format = "raw"
```

The `s3://` URI selects the S3 backend and the `example-results` bucket. The
optional URI path sets the object key prefix. `s3_objectstore_module` selects
`[modules.objectstore_results]` for the storage endpoint and credentials. That
module must use the S3 backend and have `bucket_name = "example-results"`.

For Google Cloud Storage, use `gs://` and `gcs_objectstore_module`.

```toml
[modules.screentest.shared_result_store_publisher]
publish_uri = "gs://example-archive/screen-test-results/"
gcs_objectstore_module = "objectstore_archive"
format = "raw"
```

Here `[modules.objectstore_archive]` must use the GCS backend and have
`bucket_name = "example-archive"`. To select `[modules.objectstore]`, set the
module selector to `"objectstore"`. A tenant can configure multiple named
`objectstore_*` modules and select one for ScreenTest publication.

Objectstore publication can run without an HTTP module. Configure AWS Web
Identity on the selected S3 module. See the objectstore configuration guide
for both backends. [Object storage credentials](../../objectstore/README.md)

Each execution records the selected module, backend, bucket, and key prefix
before publishing. The activity returns a nonretryable configuration error if
the recorded module is unavailable or its backend or bucket has changed. The
upload uses the loaded module's endpoint and credentials. Finish pending
publications before switching modules, changing the backend or bucket, or
pointing the endpoint at a different store with the same bucket name.

The URI path is relative to the configured bucket after removing its first `/`.
Credentials, ports, queries and fragments are rejected for objectstore URIs.
Percent-encoded path characters are decoded once; encoded slashes, backslashes,
empty path segments and `.` / `..` segments are rejected.
Percent-encode literal `%`, `?`, and `#` characters in the key prefix.
The resulting object key is:

```text
<prefix>/<dispatch|result>/<SHA-256 of the original document bytes>.json
```

The hash is calculated from the original bytes, before optional envelope
wrapping. It is separate from the document's canonical JSON `content_hash`.
Retries reuse the same key for the same source bytes and publication kind.
Workflow history carries the original file reference and the destination settings.

The objectstore activity buffers each document in memory so it can hash and
upload the same bytes. For both `raw` and `envelope`, inputs over 20,000,000 bytes
fail without upload or retry. ScreenTest checks dispatch and result documents
against a separate 16 MiB limit before publication. The encoded envelope must
fit within 4,000,000 bytes. When sizing workers, allow for concurrent buffers
and the extra memory used during encoding.

`raw` writes the original document unchanged. `envelope` writes the same metadata
envelope used by HTTP publication, including an activity-time publication
timestamp. Repeated envelope uploads can update that timestamp at the same key.
Objectstore success means the upload completed, not that a downstream ETL job or
central result store ingested it. ETL must discover, read and ingest these objects
separately. Objectstore export does not provide the synchronous fitness-decision
API and cannot satisfy a touchless `on_pass.fitness_policy` requirement.

## HTTP publication

An HTTPS `publish_uri` selects HTTP publication.

```toml
[modules.screentest.shared_result_store_publisher]
publish_uri = "https://ingest.example.com/documents"
http_auth_profile = "uploader"
format = "raw"
```

The complete posting URL is used without appending API routes. `http_auth_profile`
selects an existing `modules.http.auth` profile; omit it for endpoints that do not
require one. HTTP authentication and destination restrictions remain in the HTTP
module. Raw publication accepts HTTP 2xx; envelope publication requires HTTP 201
with `status: "Created"`. HTTP acceptance does not establish downstream storage.

A configured publisher must select exactly one transport, with the settings for
its URI scheme.

## Compatibility and rollback

HTTP configurations using `base_url` and optional `auth_profile` remain valid.
Do not mix these fields with `publish_uri` or `http_auth_profile`. When replaying
older Temporal histories, the publisher defaults a missing transport to HTTP
and a missing format to `raw`. Keep the HTTP module and any referenced auth
profiles available until pending HTTP publications finish.

Upgrade all workers handling these workflows and activities before enabling
objectstore publication. Older workers cannot process recorded objectstore
destinations. Before rolling back, pause new runs and keep the publisher and
its selected module configured until in-flight runs finish on upgraded workers.
Then restore the legacy HTTP configuration or remove the publisher section
before deploying older workers.
