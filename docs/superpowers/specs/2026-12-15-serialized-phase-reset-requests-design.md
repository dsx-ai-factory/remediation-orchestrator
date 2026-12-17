# Serialize operator requests at the start of a pipeline tick

## Intent

Give each pipeline one ordered queue for operator requests that must take effect between ticks. Processing the queue is a required step of every live tick. Before taking its planning snapshot, the tick must reach a committed outcome for every request in its batch, in submission order across all kinds. Ticks for the same pipeline already run serially. Different pipelines remain independent.

The first and only kind in this change is `reset_from_phase`. It resets specific nodes from a named phase onward. Future commands can share the queue when their effects and outcome can commit together in PostgreSQL. A command that starts external work would need a separate design for reliable dispatch.

The operator's request time determines which results lose credit. If a request arrives at 10:00, an in-flight test passes at 10:02, and the tick processes the request at 10:05, the pass counts. A result exactly at the cutoff also counts. Do not cancel running tests, wait for them, or guarantee a fresh launch. Keep the existing domain and domain-test resets unchanged.

## Operator interface

```python
request = screentest.pipeline_request_reset_from_phase(
    pipeline="example",
    phase="MNST",
    node_list="node[01-04],node09",
)
current = screentest.pipeline_get_request(
    request_id=request["request_id"],
)
```

Give each kind a typed submission function. The function chooses the kind and builds the payload after validating the operator's arguments. Scripts cannot enqueue arbitrary JSON. Submission returns once PostgreSQL has stored the request. It does not start a tick. The shared getter reads one request of any kind by ID in the caller's tenant. A malformed ID or an unknown request is an input error. A request in another tenant looks unknown.

Both calls return a dictionary with the same keys. The following field names and representation are proposed defaults.

| Key | Meaning |
| --- | --- |
| `request_id` | UUID string, stable across retries of the submission |
| `pipeline` | Submitted pipeline name |
| `kind` | Command name, initially `reset_from_phase` |
| `payload` | Operator-facing summary of the original inputs, or `None` for an unsupported kind or malformed input |
| `status` | `pending`, `applied`, or `failed` |
| `requested_at`, `processed_at` | UTC RFC 3339 timestamps. Processing time is `None` while pending |
| `result` | Kind-specific output when applied, otherwise `None` |
| `failure_reason` | Operator-readable reason for a failed command, otherwise `None` |

For a reset, both calls expose the normalized phase, sorted unique hostnames and domain counts in `payload`. Keep internal node IDs in storage. For example, if the first four nodes above belong to one domain and the fifth to another, the selection and eventual result look like this.

```python
request["payload"] == {
    "phase": "MNST",
    "reset_hostnames": ["node01", "node02", "node03", "node04", "node09"],
    "domains": [
        {"name": "domain01", "selected": 4, "total": 16},
        {"name": "domain02", "selected": 1, "total": 8},
    ],
}
# After application, phases appear in pass order.
current["result"] == {"phases": ["MNST", "E2E"]}
```

These counts describe the request even if the reset later fails. A partial selection is valid. Reset only the selected nodes and leave quorum decisions to the pipeline.

If the reader cannot decode the kind or payload, return the common fields, including status and failure reason, with `payload` and `result` set to `None`. Never expose raw stored JSON. Invalid arguments caught before enqueue remain submission errors and create no request.

The initial response normally says `pending`. A retry may see a terminal result. There is no polling loop in the submitter. Listing, cancellation, UI changes, expiration and a background processor are outside this change. A paused pipeline accumulates requests. Requests remain pending if that scope never runs again.

## Reset submission and identity

Resolve the registered name to the tenant, script name and entrypoint. Store that scope so a rename or reuse of the display name cannot redirect a request. Require a nonempty pipeline name and a syntactically valid phase other than `NONE`. Leave phase membership and successor resolution to the running tick.

Reuse the bounded hostlist expansion and reset target lookup in the screentest module. Accept exact, case-sensitive hostnames, comma-separated lists and bracket ranges on all platforms. Reject blank elements, malformed ranges, excessive expansion and an empty selection. Deduplicate hostnames and require every host to resolve through topology and the node registry. Reuse `resolveResetTargets` unchanged for multiple registry rows per hostname. It prefers current hardware, then the most recent row, and accepts a stale-only match during registry sync. After that lookup, reject distinct hostnames resolving to the same node ID. A missing host fails the whole submission. Infrastructure errors remain retryable.

Use one topology hierarchy snapshot at submission to place the selected hosts and count members. Follow the live membership logic in the screentest Domains Summary. Count unique hostnames across all racks and blocks in each domain, excluding topology placeholders. Require each selected hostname to belong to a domain in that snapshot. For each touched domain, derive `selected` from the number of stored targets. Store `total` as the count of all current members regardless of pipeline eligibility or test history. Retries and lookups return the same counts even if topology changes.

Freeze the datacenter node ID, hostname and domain for each target. Do not resolve replacements during the tick. Lookups happen through existing workflow-safe providers and activities. The enqueue activity writes only the request.

Store the original requester in an immutable, nonempty `requested_by` column at submission. Use the propagated actor ID, falling back to the workflow identity and then `store.DefaultUser` under the existing reset rules. Scripts cannot supply this value. Retries and command failures preserve it. When applying a request, the tick passes the stored `requested_by` as `ResetNodesFromPhaseArgs.CreatedBy` so cutoffs and reset markers identify the requester even when the tick runs as a different actor.

## Approaches

Use **one table with JSONB payloads and results**. Normal reads use the request ID or the pipeline's pending sequence. PostgreSQL can inspect command-specific fields for occasional investigations without dedicated indexes. A separate detail table per kind would allow more SQL constraints but require a migration and a join for each new kind. Typed Go code owns those field checks instead.

We chose **one processing activity per live tick**. Each attempt queries pending requests once, then handles each request in its own transaction. This keeps individual outcomes in PostgreSQL and avoids a growing sequence of Temporal commands.

The alternative was to list IDs in the workflow and schedule one activity per request. That makes each operation individually visible in Temporal and pins the list in workflow history, but adds scheduling overhead and more history. A separate coordinator workflow would duplicate the ordering already provided by non-overlapping ticks.

## Storage and ordering

Use `screentest_pipeline_requests` in this change's reversible migration and include it in the schema build. Keep tenant, request UUID, database-assigned sequence, script, entrypoint, submitted pipeline name, `kind`, requester, timestamps, status, processing run ID and `failure_reason` in ordinary columns. Enforce unique tenant/request ID, nonempty kind and requester, valid status and consistent outcomes. Only terminal rows have a processing time and run ID. Require a nonblank `failure_reason` exactly when the status is `failed`. Index pending rows by tenant, scope and sequence. Filter every read and mutation by tenant.

Store the immutable `payload` as a JSONB object and the `result` as a JSONB object only for applied requests, otherwise SQL NULL. For `reset_from_phase`, the stored payload contains `phase` and `domains`. Each domain contains its name, membership total and selected targets with hostname and datacenter node ID. The result contains the nonempty ordered `phases` list. The Go reset handler validates these shapes and constructs the public summary from the frozen targets. Keep command-specific fields out of queue queries and indexes.

Generate one request UUID per logical call using a replay-safe workflow side effect. Retry the enqueue activity with that same ID. On conflict return the original row without changing its selection, timestamp or outcome. An intentional second call gets a new ID. Use the database submission time at insertion, after validation, in UTC at PostgreSQL precision. Keep it unchanged on retry. The processing time never affects evidence.

Serialize the short enqueue writes for a scope by locking its registry row before allocating the sequence and timestamp. Confirm the pinned scope still owns the submitted name on first insert. A retry of an existing request returns its stored result even if the name has changed. Process requests by ascending sequence. The existing reset marker key includes a timestamp and omits the phase. Avoid equal timestamps for distinct requests in the same scope by taking a fresh database clock reading after the previous enqueue commits. Enforce uniqueness for that scope and timestamp and retry a collision with the same request ID. Do not shift the cutoff to processing time.

## Tick integration and retries

Use the shared `beginTick` path in `modules/screentest/touchless/tick.go` for both `run_pipeline` and scripts using the individual primitives. Register the spec and obtain the pipeline run ID as today. After preflight succeeds and before reading participation, routing, evidence or making plans, synchronously await `ProcessPendingPipelineRequests`. Skip it for dry runs. Gate the new workflow command with the existing `changeVersion` pattern so recorded workflows replay without issuing a new command. Relay through the existing screen test capability and module activity boundary.

Pass the run ID, resolved scope and the tick's encoded spec to the activity. If there is work, decode that spec once per attempt with `pipeline.DecodeSpecPhases`. Do not load a newer registry spec on retry or pin a spec at submission. The tick's spec determines the current validators and successors, including phases added since submission.

### Read pending requests once per attempt

Select the IDs of all committed pending requests for the tick's tenant, script and entrypoint in ascending sequence order. An empty result returns immediately with no writes. Process the returned list once. Requests arriving after that query wait for the next attempt or the next live tick. There is no saved batch boundary and no change to the pipeline registration table.

For example, tick 42 reads requests 101 and 102. Request 103 arrives while they are being processed. If both commits succeed but the activity acknowledgement is lost, the retry reads only 103 and processes it before tick 42 plans work. If the first attempt returns successfully, 103 waits for the next live tick.

Ticks run serially per pipeline. For each ID in order, lock the tenant- and scope-matched request row in a fresh transaction and recheck its status. Skip terminal requests. Duplicate attempts must acquire rows in the same order and must not skip locked predecessors. Use the activity's run ID to record which tick processed the request. Check the activity context before querying, between requests and before committing. A committed request stands even if its tick later fails.

The queue owns locking, ordering and recording outcomes. After locking a pending row, dispatch on `kind` in Go. Each handler decodes and validates its typed input, checks it against the running tick, then applies its effects using the queue's transaction. It returns a typed result or an error. Only the queue commits. Adding a kind requires a typed submitter, handler and public representation. It shares the existing pending query and tick activity.

### Command failures and tick failures

A command either applies or fails on its first completed attempt. There is no per-command retry counter. A failed command has a durable outcome, so the tick can process the next request. An infrastructure error prevents the tick from establishing an outcome and must propagate to the tick.

| Outcome | Transaction and tick behavior |
| --- | --- |
| Applied | Commit the command effects together with `applied`, the typed result, processing time and run ID. Continue in order. |
| Command failure | An unsupported kind, malformed payload, business rule violation or other command-specific error fails that request. Discard all its effects, commit `failed` with a useful reason, processing time and run ID, then continue. An operator can submit a new request after resolving the cause. |
| Infrastructure failure | If the database is unavailable, the activity is interrupted or the queue cannot reliably read, roll back or persist an outcome, stop immediately and return the error. Do not process later requests or take the planning snapshot. |

Keep the request row locked while discarding command effects. For handlers that can fail after writes, take a savepoint after locking the row and roll back to it before recording `failed`. A handler that detects all command failures before its first write needs no savepoint. Propagate infrastructure errors through the activity error path. Never turn a failed outcome write into a command failure.

Use the existing activity retry policy for infrastructure errors. If retries are exhausted, fail the tick. Each attempt rereads pending rows, so an interrupted commit is resolved from durable state. Previously committed outcomes stand, and uncommitted requests remain pending for recovery. A failure in the tick's own preflight or spec decoding also fails the tick before planning.

For `reset_from_phase`, call the store's `resetNodesFromPhase` helper with the frozen targets, requester, `ResetAt = requested_at`, scope and running spec. Save the ordered phases it returns. Keep validation before the first write. A missing phase or other `ErrResetValidation` fails the whole command. For an outstanding breakfix handoff, name the affected hosts in the reason. Preserve the helper's pass traversal, evidence cutoffs, transition markers and conditional state rewind.

## Verification and scope

- Round-trip the typed reset payload and result through JSONB. Verify that submission and generic lookup expose the same public fields, omit internal IDs and return `None` for `result` while pending or failed.
- Exercise ordering across kinds with a test-only second kind. Place an unsupported kind and a malformed payload between valid requests. Verify that both failures are visible by ID, expose no raw payload and allow the next command to run before planning.
- Exercise submission and lookup through Starlark, including hostlist limits, partial misses, replacement hardware, name reuse, tenant isolation and enqueue retries.
- Submit as one actor and process as another. Verify the original requester on the request, cutoffs and reset markers, including after retries. Check attribution on failed requests and the default user when no identity is available.
- Submit a partial selection spanning domains with duplicate hosts and multiple blocks per domain. Check sorted counts, placeholder exclusion and unchanged results after topology changes. Verify that only selected nodes receive reset markers.
- Use database tests for ordered overlapping requests and duplicate attempts. Verify a command failure leaves no partial effects and records its reason. Force an infrastructure error while recording that failure and verify the tick stops with the request still pending. Cover the 101–103 example both with and without a retry, including a retry after an empty first query.
- Test request-time evidence before, at and after the cutoff. Preserve earlier passes and newer node transitions. Cover changed successors, a removed target and an outstanding handoff affecting only one selected node.
- Verify live tick ordering, dry runs, pre-change replay, planning after a command failure, and tick failure before planning on exhausted infrastructure retries followed by recovery on the next live tick. Exercise both shared tick entry paths.
- Regenerate the Starlark reference and module catalog, run the relevant Bazel tests and build docs. Keep the existing synchronous reset APIs and task schedules unchanged.

The builder can choose private type names, SQL query layout, timeout values and fixture organization.
