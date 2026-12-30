# Repair episode domain

This package owns the existing repair event names, episode association rules,
ticket and episode closure, current-episode reads, and ownership interpretation.
It uses the shared `node_history` table and its existing `breakfix_id` sequence.
It does not register a module, schedule workflows, or change ingestion decisions.

The legacy `history` module delegates to this package while keeping its existing
Go and Starlark APIs, record type, activity names, and payloads. Using history or
Slurm therefore does not require enabling the Break-Fix workflow module. Repair
reporting queries and integrity checks remain in the history adapter for
subsequent extraction.

`NewStore` accepts a pgx pool or transaction. The caller owns a supplied
transaction. Inserts record write-attempt metrics through `sdk/history`, including
failed and rolled-back attempts, without requiring the history module.

`InsertLegacy` preserves the existing insertion policy: entry events allocate a
new episode, while other associated events infer the episode from the preceding
entry or allocate an ID when no entry exists. The legacy adapter routes presence,
prediction, and slow-node events separately, preserving their zero association.
These event definitions remain outside this package.

New callers with an authoritative episode ID can append explicitly associated
events through `sdk/history`; the SDK never assigns the ID itself. `CloseTicket`
preserves the opening assignment's ID even when a newer episode has begun, and
serializes concurrent resolution attempts using the existing row lock.

`CurrentBreakfixEvents` retains the latest-entered-episode rule and two-read
behavior. A closed latest episode returns no events; it does not fall back to an
older open episode. `CurrentOwnershipEvent` preserves ticket resolution,
quarantine precedence, event ordering, and episode boundaries.

This extraction does not create a repair-state table, enforce one active repair
per node, make ordinary inserts idempotent, or implement ladder recovery.
`breakfix.accept()` still records only the orchestration ingestion decision; it
does not automatically open a repair episode.
