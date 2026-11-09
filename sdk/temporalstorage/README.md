# External storage after Temporal compression (prototype)

This opt-in safety net uses [Temporal external storage](https://docs.temporal.io/develop/go/data-handling/external-storage), a [public preview feature](https://temporal.io/changelog/external-storage-public-preview). It builds on NRO's existing payload compression and does not require rewriting scripts or node-registry populators. The preview API and reference format can change; test SDK/driver upgrades against existing stored histories.

## Behavior

1. The existing data converter serializes the value and applies zlib when compression is enabled and reduces its size.
2. The native SDK measures the serialized **encoded** payload, including metadata. Values below the configured threshold remain in Temporal.
3. At or above the threshold (default **1.8 MB / 1,800,000 bytes**), the SDK stores that payload in the selected object store and sends a small reference to Temporal. This happens before the RPC; it is not a retry after Temporal rejects a payload.
4. Readers fetch the object, verify its SHA-256 integrity, then decompress and deserialize it normally. Plain, compressed-inline, and stored payloads can coexist in one history.

Storage is configured on the shared Temporal client and inherited by its workers. It applies to SDK-supported payload surfaces, including activity and workflow inputs/results and query results; it is not limited to activities. Search attributes are not offloaded. Per-payload thresholds cannot prevent aggregate request/command limits when many smaller payloads are combined. Worker memory and history event-count limits also remain. Keep the threshold below the deployment's smallest relevant server limit; this default leaves headroom below both 2 MB and 2 MiB limits.

## Configuration

Keep compression enabled with `MAESTRO_TEMPORAL_PAYLOAD_COMPRESSION=true`. Configure storage through process environment variables or CLI flags:

```sh
# GCS is the default backend. Switch to read-write only after every reader is ready.
export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_MODE=read-only
export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_GCS_BUCKET=deployment-temporal-payloads

# Optional overrides; these sizes are already the defaults.
# export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_PAYLOAD_SIZE_THRESHOLD_BYTES=1800000
# export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_MAX_PAYLOAD_SIZE_BYTES=52428800
```

For S3 or an S3-compatible service, explicitly select the S3 backend:

```sh
export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_MODE=read-only
export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_BACKEND=s3
export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_S3_BUCKET=deployment-temporal-payloads
export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_S3_REGION=us-east-1

# For a tested S3-compatible service:
# export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_S3_ENDPOINT=https://s3.example.com
# export MAESTRO_TEMPORAL_EXTERNAL_STORAGE_S3_USE_PATH_STYLE=true
```

GCS uses Google Application Default Credentials, including an existing GKE Workload Identity. No S3 region, endpoint, HMAC key or service-account key file is required. Grant the workload identity `storage.objects.get` and `storage.objects.create` on the bucket; listing and deletion are not required. The bucket must already exist. The backend reuses Temporal's content-addressed reference and integrity logic with native Google Cloud Storage API calls and a distinct `gcs` driver identity.

Existing S3 deployments must explicitly set `MAESTRO_TEMPORAL_EXTERNAL_STORAGE_BACKEND=s3` before upgrading. Backend selection registers one driver. Switching an existing deployment from S3 to GCS does **not** migrate stored objects or make its old S3 references readable. Keep the original backend/bucket available for histories that already reference it.

The equivalent S3 CLI options are `--temporal-external-storage-backend=s3`, `--temporal-external-storage-mode=read-only`, `--temporal-external-storage-s3-bucket=deployment-temporal-payloads` and `--temporal-external-storage-s3-region=us-east-1`. See the [complete option reference](../../config/README.md#temporal-external-storage). Explicit CLI flags override environment variables. Storage defaults to `disabled` with backend `gcs`; size defaults are 1.8 MB and 50 MiB, and path-style requests default to false.

Settings apply to all tenants in the process and require a restart. They are independent of tenant TOML and database configuration. Malformed values and invalid active settings fail startup. The Helm chart has no dedicated storage values yet; set these variables through its existing `extraEnv` option.

Modes:

- `disabled`: no storage driver or cloud credential lookup. Use only before offloading begins, or after proving no retained histories/results need objects.
- `read-only`: retrieve existing references without creating new ones. This is the rollback mode; oversized new payloads can fail again.
- `read-write`: retrieve references and offload new payloads at the threshold. The 50 MiB default maximum is a per-object guard, not a Temporal limit.

S3 credentials use the AWS SDK default chain (workload identity, environment, or shared AWS config). Credentials do not belong in TOML or workflow history. Provision a dedicated bucket per deployment, scoped read/write credentials, transport security and encryption at rest. The driver needs object GET/HEAD/PUT, not deletion. Reads are restricted to the configured bucket even if the identity has broader access. Test the selected backend against the actual deployment service before rollout.

## History, UI and replay

NRO resolves references after the SDK returns history, outside its RPC deadline. Live history readers hydrate events as they consume them; replay resolves retained events before analysis. Hydration preserves caller cancellation and has a ten-minute budget per resolution. The native storage driver fetches batches of up to eight distinct references concurrently. Missing payloads fail the read. The SDK handles pagination and encoded history batches; persisted history is unchanged.

The existing `/api/v1/temporal-codec` endpoint supports `/encode`, `/decode`, and `/download` through the SDK's storage-aware handler. It fetches objects before decompressing them. With storage enabled, this endpoint requires authenticated deployment-wide `site:admin` access and enforced authorization: arbitrary reference bodies do not provide a trustworthy tenant identity. Without storage it retains the existing workflow-view scope. NRO's own history views continue using their existing authorization and server-side decoding. Use the same-origin Temporal UI and existing codec settings; workers never call this endpoint.

The replay CLI accepts the same storage flags and environment variables for replay, analysis and cache modes. Module config flags continue to configure replay modules; cache mode does not need module TOML for storage. Use `read-only` with valid storage credentials when opening exported histories that contain references. NRO's cache command hydrates referenced payloads; such exported files may therefore be much larger and contain sensitive data. Ordinary compressed histories remain readable without storage configuration.

## Rollout and failure handling

- Provision and test object storage, credentials, tenant access isolation, capacity monitoring and backups before enabling writes. This code creates no infrastructure and changes no deployment.
- Deploy storage-capable readers/workers in `read-only` first, including replay tools and any other Temporal clients. Then enable `read-write` consistently and canary with payloads that remain oversized after compression.
- Validate activity input/result, workflow/query result, mixed histories, worker restart/replay, NRO views and Temporal UI against the actual backend. Include missing objects, denied credentials, corruption, latency/outage and multi-tenant authorization tests.
- Retain objects for as long as any active workflow, retained/archived history, reset or replay may reference them. Long-running workflows make simple age-based expiry unsafe. Start with **no automatic expiry**; this prototype has no garbage collection or deletion.
- A failed write fails the operation; it does not send an oversized value inline. A missing/corrupt object or failed read fails the operation that needs it. Existing inline values do not require storage. Restore objects/access to recover; Temporal's reference cannot reconstruct deleted data.
- Roll back to `read-only`, keeping bucket access and storage-aware code available. Rolling back to a binary without storage support is unsafe once references exist.

## Observability

Existing `maestro_temporal_payload_size_bytes{stage="after",source="sdk"}` continues measuring the encoded size **before offloading**, so compression effectiveness remains visible. Additional low-cardinality metrics are:

- `maestro_temporal_external_storage_operations_total{operation="store|retrieve",outcome="success|error"}`: driver calls, including failures. Alert on storage errors and unexpected sustained offloading.
- `maestro_temporal_external_storage_payload_bytes_total{operation="store|retrieve"}`: successfully processed encoded payload bytes.
- `maestro_temporal_external_storage_duration_seconds{operation="store|retrieve",outcome="success|error"}`: call latency, including failures.

These metrics describe calls, not unique objects or occupied capacity; retries, replay and content-addressed deduplication affect counts. Use storage-provider metrics for occupied/free space, object count, backend availability and request errors. Deployment alert rules, dashboards, bucket provisioning, retention/backup policy and production validation remain rollout work.
