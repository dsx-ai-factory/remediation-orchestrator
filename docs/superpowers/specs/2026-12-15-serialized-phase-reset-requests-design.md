# Process phase reset requests at the start of a pipeline tick

## Intent

An operator requests a reset for specific nodes from a named phase onward. The next live tick for that pipeline applies the request before planning work. This keeps the reset from changing state underneath an executing tick. Ticks for the same pipeline already run serially. Different pipelines remain independent.

The operator's request time determines which results lose credit. If a request arrives at 10:00, an in-flight test passes at 10:02, and the tick processes the request at 10:05, the pass counts. A result exactly at the cutoff also counts. Do not cancel running tests, wait for them, or guarantee a fresh launch. Keep the existing domain and domain-test resets unchanged.

## Operator interface

```python
request = screentest.pipeline_request_reset_from_phase(
    pipeline="example",
    phase="MNST",
    node_list="node[01-04],node09",
)
result = screentest.pipeline_get_reset_from_phase_request(
    request_id=request["request_id"],
)
```

Submission returns once PostgreSQL has stored the request. It does not start a tick. The getter reads one request by ID in the caller's tenant. A malformed ID or an unknown request is an input error. A request in another tenant looks unknown.

Both calls return a dictionary with the same keys. The following field names and representation are proposed defaults.

| Key | Meaning |
| --- | --- |
| `request_id` | UUID string, stable across retries of the submission |
| `pipeline`, `phase` | Submitted pipeline name and normalized starting phase |
| `reset_hostnames` | Sorted unique hostnames selected at submission |
| `domains` | One entry per selected domain, sorted by name, with `name`, `selected` and `total` |
| `status` | `pending`, `applied`, or `rejected` |
| `requested_at`, `processed_at` | UTC RFC 3339 timestamps. Processing time is `None` while pending |
| `phases` | Applied phase names in pass order, empty until applied |
| `rejection_reason` | Operator-readable reason for rejection, otherwise `None` |

The node list can span any number of domains. For example, if the first four nodes above belong to one domain and the fifth to another, both calls return the same selection summary.

```python
[
    {"name": "domain01", "selected": 4, "total": 16},
    {"name": "domain02", "selected": 1, "total": 8},
]
```

These counts describe the request even if it is later rejected. A partial selection is valid. Reset only the selected nodes and leave quorum decisions to the pipeline.

The initial response normally says `pending`. A retry may see a terminal result. There is no polling loop in the submitter. Listing, cancellation, UI changes, expiration and a background processor are outside this change. A paused pipeline accumulates requests. Requests remain pending if that scope never runs again.

## Submission and identity

Resolve the registered name to the tenant, script name and entrypoint. Store that scope so a rename or reuse of the display name cannot redirect a request. Require a nonempty pipeline name and a syntactically valid phase other than `NONE`. Leave phase membership and successor resolution to the running tick.

Reuse the bounded hostlist expansion and reset target lookup in the screentest module. Accept exact, case-sensitive hostnames, comma-separated lists and bracket ranges on all platforms. Reject blank elements, malformed ranges, excessive expansion and an empty selection. Deduplicate hostnames and require every host to resolve through topology and the node registry. Reuse `resolveResetTargets` unchanged for multiple registry rows per hostname. It prefers current hardware, then the most recent row, and accepts a stale-only match during registry sync. After that lookup, reject distinct hostnames resolving to the same node ID. A missing host fails the whole submission. Infrastructure errors remain retryable.

Use one topology hierarchy snapshot at submission to place the selected hosts and count members. Follow the live membership logic in the screentest Domains Summary. Count unique hostnames across all racks and blocks in each domain, excluding topology placeholders. Require each selected hostname to belong to a domain in that snapshot. For each touched domain, `selected` counts distinct requested hosts and `total` counts all current members regardless of pipeline eligibility or test history. Store the summary with the request. Retries and lookups return the stored counts even if topology changes.

Freeze the datacenter node ID, hostname and domain for each target. Do not resolve replacements during the tick. Lookups happen through existing workflow-safe providers and activities. The enqueue activity writes only the request.

Store the original requester in an immutable, nonempty `requested_by` column at submission. Use the propagated actor ID, falling back to the workflow identity and then `store.DefaultUser` under the existing reset rules. Scripts cannot supply this value. Retries and rejection preserve it. When applying a request, the tick passes the stored `requested_by` as `ResetNodesFromPhaseArgs.CreatedBy` so cutoffs and reset markers identify the requester even when the tick runs as a different actor.

## Approaches

We chose **one processing activity per live tick**. Each attempt queries pending requests once, then handles each request in its own transaction. This keeps individual outcomes in PostgreSQL and avoids a growing sequence of Temporal commands.

The alternative was to list IDs in the workflow and schedule one activity per request. That makes each operation individually visible in Temporal and pins the list in workflow history, but adds scheduling overhead and more history. A separate coordinator workflow would duplicate the ordering already provided by non-overlapping ticks.

## Storage and ordering

Add a reversible migration for `screentest_pipeline_phase_reset_requests` and include it in the schema build. Store tenant, stable request UUID, a database-assigned sequence, pipeline scope and submitted name, normalized target phase, immutable node selection and domain counts, `requested_by`, requested time, status, processed time, processing run ID, applied phase names and rejection reason. A JSONB array of target records keeps each node's identifiers together. Enforce unique tenant/request ID, valid status and consistent outcome fields. Index pending rows by tenant, scope and sequence. Filter every read and mutation by tenant.

Generate one request UUID per logical call using a replay-safe workflow side effect. Retry the enqueue activity with that same ID. On conflict return the original row without changing its selection, timestamp or outcome. An intentional second call gets a new ID. Use the database submission time at insertion, after validation, in UTC at PostgreSQL precision. Keep it unchanged on retry. The processing time never affects evidence.

Serialize the short enqueue writes for a scope by locking its registry row before allocating the sequence and timestamp. Confirm the pinned scope still owns the submitted name on first insert. A retry of an existing request returns its stored result even if the name has changed. Process requests by ascending sequence. The existing reset marker key includes a timestamp and omits the phase. Avoid equal timestamps for distinct requests in the same scope by taking a fresh database clock reading after the previous enqueue commits. Enforce uniqueness for that scope and timestamp and retry a collision with the same request ID. Do not shift the cutoff to processing time.

## Tick integration and retries

Use the shared `beginTick` path in `modules/screentest/touchless/tick.go` for both `run_pipeline` and scripts using the individual primitives. Register the spec and obtain the pipeline run ID as today. After preflight succeeds and before reading participation, routing, evidence or making plans, synchronously await `ProcessPendingPhaseResets`. Skip it for dry runs. Gate the new workflow command with the existing `changeVersion` pattern so recorded workflows replay without issuing a new command. Relay through the existing screen test capability and module activity boundary.

Pass the run ID, resolved scope and the tick's encoded spec to the activity. If there is work, decode that spec once per attempt with `pipeline.DecodeSpecPhases`. Do not load a newer registry spec on retry or pin a spec at submission. The tick's spec determines the current validators and successors, including phases added since submission.

### Read pending requests once per attempt

Select the IDs of all committed pending requests for the tick's tenant, script and entrypoint in ascending sequence order. An empty result returns immediately with no writes. Process the returned list once. Requests arriving after that query wait for the next attempt or the next live tick. There is no saved batch boundary and no change to the pipeline registration table.

For example, tick 42 reads requests 101 and 102. Request 103 arrives while they are being processed. If both commits succeed but the activity acknowledgement is lost, the retry reads only 103 and processes it before tick 42 plans work. If the first attempt returns successfully, 103 waits for the next live tick.

For each ID in order, lock the tenant- and scope-matched request row in a fresh transaction and recheck its status. Skip terminal requests. Duplicate attempts must acquire rows in the same order and must not skip locked predecessors. Check the supplied run against existing pipeline runs for that tenant and scope before applying a pending request. Stop a superseded attempt if a newer tick has taken over. Honor cancellation and activity deadlines before querying, between requests and before committing. Use activity heartbeats for long lists. A committed request stands even if its tick later fails.

| Outcome | Transaction and tick behavior |
| --- | --- |
| Valid request | Call `pipeline.ResetNodesFromPhase` in the transaction with the stored targets, submitter, `ResetAt = requested_at`, scope and running spec. Save the actual ordered phases, processing run and `applied` result in the same commit. |
| Invalid request | If any selected node has a recorded outstanding breakfix handoff, reject the whole request and name the affected hosts. Reject a missing phase or other `ErrResetValidation` with a useful reason. Leave no reset effects. Record `rejected` and continue. |
| Infrastructure failure | Roll back the current request and propagate the error. Stop before planning. Each retry queries pending requests again. If retries are exhausted, the tick fails and the next live tick can pick up remaining pending rows. |

Reuse the store helper's validation, pass traversal, evidence cutoffs, transition markers and conditional state rewind from #208. Have the store expose the resolved phase names from the same preparation that writes the cutoffs. Keep all request validation before the first reset write. Roll back the transaction if any write fails. Record terminal status and `processed_at` only for committed outcomes. A rejected request never becomes pending again. A fresh submission is required after breakfix returns.

## Verification and scope

- Exercise submission and lookup through Starlark, including hostlist limits, partial misses, replacement hardware, name reuse, tenant isolation and enqueue retries.
- Submit as one actor and process as another. Verify the original requester on the request, cutoffs and reset markers, including after retries. Check attribution on rejected requests and the default user when no identity is available.
- Submit a partial selection spanning domains with duplicate hosts and multiple blocks per domain. Check sorted counts, placeholder exclusion and unchanged results after topology changes. Verify that only selected nodes receive reset markers.
- Use database tests for ordered overlapping requests, an invalid request between two valid ones, transactional rollback, duplicate attempts and superseded attempts. Cover the 101–103 example both with and without a retry, including a retry after an empty first query.
- Test request-time evidence before, at and after the cutoff. Preserve earlier passes and newer node transitions. Cover changed successors, a removed target and an outstanding handoff affecting only one selected node.
- Verify live tick ordering, dry runs, pre-change replay, processing failure before planning and the next tick's ability to recover. Exercise both shared tick entry paths.
- Regenerate the Starlark reference and module catalog, run the relevant Bazel tests and build docs. Keep the existing synchronous reset APIs and task schedules unchanged.

The builder can choose private type names, SQL query layout, timeout values and fixture organization.
