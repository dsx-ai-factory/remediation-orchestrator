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
activities, and the `history.NodeHistory` type. It records metrics and delegates
general reads, basic mutations, and non-repair event writes to this SDK. Repair
episode association and lifecycle operations use
[`modules/breakfix/episode`](../../modules/breakfix/episode/README.md).
