# Shared node history storage

`sdk/history` provides tenant-scoped access to the existing `node_history` table.
It accepts a pgx pool or transaction and does not require loading a Starlark
module or registering Temporal activities.

```go
store := history.NewStore(pool)
record, err := store.Append(ctx, &history.Record{
    Hostname:  "node-001",
    EventType: history.SEEN,
})
```

`Append` preserves an explicitly supplied `BreakfixID`; zero leaves the event
unassociated. It does not allocate repair IDs, infer an episode from a hostname,
or validate repair transitions. The event type must exist in the database enum.
The returned record includes database-generated metadata; the input is unchanged.

`Query` returns a page and its total count before pagination. `Select` returns
only the page. `LastEventsByType` returns the latest event for each requested
hostname/type, resolving timestamp ties by ID. Filters support time ranges,
event types, tags, ordering, and pagination. All reads and mutations use the
context tenant, retaining the application's default-tenant behavior when the
context has no tenant UUID.

Construct a store with a transaction to commit events alongside domain records.
The caller commits or rolls back that transaction. `SelectForUpdate` requires a
transaction-backed store. `Query` uses separate count and page statements;
snapshot consistency depends on the transaction's isolation level.

The stored record and filters retain the legacy cluster field for existing
callers. New integrations should use tenant scoping.

## History and repair integration

`modules/history` exposes Starlark functions, event constants, Temporal
activities, and the `history.NodeHistory` type. It delegates general reads, basic
mutations, and non-repair event writes to this SDK. Repair episode association and
lifecycle operations use
[`modules/breakfix/episode`](../../modules/breakfix/episode/README.md).

## Node presence

`NodePresences` returns the first `SEEN`, latest `SEEN`, and latest `UNSEEN`
timestamps for each host, ordered by hostname. `NodePresence.Departed` reports a
departure only when `LastUnseen` is later than `LastSeen`, or no `SEEN` remains.
Equal timestamps count as present. `KnownHosts` returns sorted hostnames that
have a `SEEN` and are not departed. These reads use the context tenant; the
legacy cluster argument on `KnownHosts` and `RecordSeenNodes` remains available
for existing callers. Pass an empty string for tenant-wide presence.

```go
seen, unseen, err := store.RecordSeenNodes(ctx, workflowID, runID, "", hostnames)
```

`RecordSeenNodes` treats the input as a complete snapshot: new and returning
hosts receive `SEEN`, missing known hosts receive `UNSEEN`, and unchanged hosts
produce no event. An empty snapshot marks all known hosts in scope unseen.
The input should contain unique hostnames, and callers must coordinate concurrent
snapshot writers. This method does not serialize competing snapshots.

All snapshot writes commit together. Failure returns zero counts and rolls back
its writes. A transaction-backed store uses a nested transaction, leaving the
outer commit or rollback to its caller. Events retain workflow/run provenance
and have no repair episode association.
Each snapshot uses a timestamp later than the preceding census events, so
successive snapshots remain ordered within one caller transaction.

## Event metrics

`Append` and `RecordSeenNodes` automatically record
`maestro_history_events_total` through the application's OpenTelemetry provider;
the history module need not be enabled. The counter measures write attempts,
including failed and rolled-back writes. An unchanged presence snapshot emits
no events and does not increase the counter.

The existing meter name, instrumentation version, and labels are preserved:
`event_type`, the legacy cluster label, and nonempty `model`, `failure`, `resolved`,
and `status` tags. Tenant and deployment attributes come from the application's
telemetry configuration. Read operations do not increase the counter.

Writers using custom SQL, such as the repair episode store, call
`RecordWriteAttempt` immediately before an insert. Callers using `Append` must
not call it separately, because that would count the same attempt twice.
