# Changelog for Schema 3.0.0

## Changes from 2.1.0 to 3.0.0

3.0.0 is a full rewrite of the document, not an increment on 2.x. It is the
test decision record agreed by the L2/L3 working group: the contract by which a
test framework reports what it measured and what it concluded, to a consumer
that will combine that with everything else it knows before deciding anything
about hardware. Nothing is carried forward except `error`, brought in line with
3.0.0's naming and without `details`, and the units vocabulary. A 2.x payload is
not a valid 3.0.0 payload.

### The organising idea

Evidence and conclusions are kept apart, and the rules are kept somewhere else
again.

- A test records **metrics**: what it measured, over which **targets**.
- A **criterion** records a rule: this metric, this comparison, this threshold,
  this much gating. Each rule is written out where it was applied.
- A **verdict** records what came of applying those rules to that test.

A verdict is therefore about a test rather than about an entity. A test spanning
eight nodes produces one measurement and one verdict, and which of the eight to
blame cannot be divided out of it. 2.x carried a `suspected` list for exactly
that gap, and 3.0.0 drops it: a framework that does know which node was bad
reports a result over that node alone, carrying its view as a metric and a
verdict like any other. An opinion is then evidence a criterion can read, not a
second kind of claim in a second place with references nothing can check.

See [`ontology_results.mmd`](../3.0.0/ontology_results.mmd) for the diagram.

### Breaking changes

#### Root shape

`test_id`, `cluster_id`, `test_type`, `timestamp`, `result_summary`,
`execution_summary`, `environment` (as an object) and `results` (as an object)
are all gone. The root is now an envelope of identity and execution context
carrying `results[]`.

New identity and threading fields: `record_id`, `correlation_id`, `run_id`,
`parent_run_id`, `retry_record_ids`, `content_hash`. Of these
`correlation_id` matters most: it is minted by the consumer when it commissions
work and echoed here unchanged, and it is what ties a request, its results, and
any later message about the same run into one thread.

Required at the root: `schema_version`, `record_id`, `correlation_id`,
`framework`, `started_at`, `results`.

Optional `output_location` is the root the framework put its output under, as a
URI. It does not depend on the dispatch: a framework may have a destination
configured of its own, and the dispatch then says nothing about it. The root can
hold more than the listed `artifacts`, so an investigator can find it from the
record alone. It is a separate field rather than the dispatch's `capture`,
because a dispatch's `output_sink` can be a presigned target and a record is
kept and read widely, and because `delivery` is a request with no meaning as a
fact. It stays optional because a framework with no such root has nothing to
put here.

Optional `location.pool` names the group of machines the tests were scheduled
onto, typed so that one field serves every scheduler: `SLURM_CLUSTER`, named by
the Slurm `ClusterName`; `K8S_NODE_POOL`, named `<cluster>/<node pool>` because
pool names repeat across clusters; or `OTHER`. It sits in `location` beside
`datacenter` rather than in it, because one datacenter can hold several pools,
and grouping by datacenter should keep meaning one place. It is the key
consumers filter results by when they ask what ran where, and a name holds no
comma so that several can be asked for in one comma-separated list. Adding it
leaves records without it as they were.

#### `producer` becomes `framework`

2.1.0's `producer{name,version}` is renamed to `framework{name,version}` and is
now required. The rename is not cosmetic: `framework` names the capability
schema that this record's opaque payloads validate against, and it is the same
definition a dispatch uses to name the framework it expects, so a consumer can
compare what was asked for with what ran. A record carries the version that ran;
a dispatch names the framework only and cannot carry a version.

#### `pass_criteria` becomes a criterion carried by its evaluation

**2.x**: each metric carried its own `pass_criteria` object: an `expected`, a
`tolerance`, a `min` and a `max`, with the comparison left implicit.

**3.0.0**: the rule is an explicit `criterion` object, and it is carried inside
the `evaluation` it produced — so a verdict's evaluations each hold the rule
applied and the outcome it reached, and reading why a test failed needs no
lookup anywhere else in the document. Each is read where it
was applied, against the metric it applied to.

A criterion carries the metric it read, in full, as a child. Naming it instead
would be a reference nothing in JSON Schema can check, and a check whose metric
has gone missing is worse than one that is absent: it still reads as evidence.
The metric is therefore written twice, once in the result's `metrics` and once
under the criterion that judged it, and that duplication is the price of a rule
that cannot come apart from its number. A criterion travelling down in a
dispatch has nothing to carry, since nothing has been measured, so it names the
metric with `metric_name` instead; exactly one of the two is present, which is
also how you tell which direction a criterion is going.

It does not name the test either way: inside an evaluation, the enclosing result
already settles that, so repeating it would only create a second place for the
two to disagree. Its comparison is an explicit `operation` (`GE`/`LE`/`GT`/`LT`/`EQ`/
`NE`/`IN`/`OUT`) with `limit`, or `min` and `max` for the range operators; the
schema enforces that the thresholds present match the operator chosen. It also
carries `level` (`BLOCKING`/`WARNING`/`INFO`), which is what makes it possible
to measure a run against a stricter future bar without failing anything, and
`source`, `version` and `resolved_from` for provenance.

`criterion_id` is required and is the same in every copy of a rule. Containment
means one bar applied across two hundred tests is written two hundred times, and
nothing in the schema prevents two copies from disagreeing; `criterion_id` is
what makes the copies recognisable as one logical rule, and checking that copies
sharing an id are identical is an ingestion-time job. An earlier draft kept a
single record-level `criteria` table that evaluations referenced by id, which
avoided the duplication at the cost of making no evaluation readable on its own.

`actual_vs_expected` is dropped. It was a derived value, and a derived value
stored alongside its inputs is a way for a document to contradict itself.

#### `verdict` replaces `status` and `result_summary`

A result's outcome is now an object, because there were always two questions
and 2.x had one field for them:

- `status` (`PASS`/`FAIL`) — did the test meet its bar.
- `execution_state` (`COMPLETED`/`ERRORED`/`SKIPPED`/`CANCELLED`) — did the run
  happen at all.

`COMPLETED` is the right value for a test that ran perfectly well and missed its
bar; that is `COMPLETED` with `status: FAIL`. Anything other than `COMPLETED`
means nothing was measured, so `status` is absent.

The working-group draft had five execution states, adding `TIMED_OUT` and
`CRASHED`. Those are dropped deliberately. They answer *how* the infrastructure
broke, which is a different question from *whether it ran*, and which
`error.category` (it already distinguishes `TIMEOUT_ERROR` and the rest) and
`reason_code` already answer. Splitting one question across two vocabularies is
what made the original five values impossible to tell apart in review.

Of the three kept, `FAILED` is renamed `ERRORED`: it sat one field away from a
status of `FAIL` and meant something else entirely, a broken harness rather than
hardware that missed its bar. `SKIPPED` is new, for a test deliberately not run.

`verdict` also carries `reason_code` — a short machine-readable failure
signature, usable for routing and for asking whether this failure has been seen
before, which free text cannot serve — plus `evaluations`, `note`, `decided_at`,
`is_retryable` and `error`.

A verdict requires `execution_state` and `decided_at`: it exists only once a run
has ended, so it can always say how it ended and when that was settled. `status`
stays optional, because whether a test met its bar is a different question from
whether it ran, and a run that produced nothing to judge has no answer to the
first.

Partial and in-flight records are still legitimate, but they are expressed by
the absence of a verdict rather than by an empty one. A result carries a verdict
when `is_complete` is true and carries none when it is false, both enforced, so
a missing verdict means "still running" and never "finished but unreported". An
earlier draft made every verdict field optional and required the object itself,
which put the optionality in the wrong place: every result carried a verdict,
and a reader could not tell one that concluded nothing from one that had not
been reached.

#### Every id names the entity it identifies

No field in 3.0.0 is called just `id`. A record carries a dozen kinds of
identifier, and a bare `id` forces the reader to work out which one is meant
from its position in the document.

| Entity | Identifier | Referenced as |
|---|---|---|
| record | `record_id` | `retry_record_ids` |
| run | `run_id` | `parent_run_id` |
| commissioned work | `correlation_id` | (echoed, never referenced) |
| requested test | `invocation_id` | (echoed, never referenced) |
| result | `result_id`, unique within its record | cited from outside the record, beside its `record_id` |
| target | `target_id`, in `target_identifiers` | `parent_target_identifier` |
| artifact | `artifact_id` | `artifact_ids`, `evidence.artifact_ids` |
| criterion | `criterion_id` | repeated in every copy of the rule; the metric it read is carried, not named |

So `target.id` is now `target_id`, held in a list of typed
`target_identifiers`, `target.parent_id` is `parent_target_identifier`, and
the artifact's `id` is `artifact_id`, matching the `artifact_ids`
that point at it. The definition itself is `artifact`, not `evidence_descriptor`
as an earlier draft had it: the record calls them artifacts everywhere else, and
one name for one thing is worth more than a more descriptive second one.

#### Hosts become typed targets

2.x named hosts. 3.0.0 has `target{target_identifiers, target_type,
parent_target_identifier}` where `target_type` is one of `NODE`, `GPU`, `DPU`,
`LINK`, `RACK`, `DOMAIN`, `CLUSTER`, `SITE`, `FABRIC`, `OTHER`. A framework
that measures a single GPU or a whole fabric can now say so, instead of having
to present everything as a node.

A target carries every identifier it goes by, each a `target_id` typed by a
`target_id_type`: `HOSTNAME`, `SERIAL_NUMBER`, `ASSET_TAG`, `REGISTRY_ID`,
`UUID`, `FW_CLASS`, `MAC_ADDRESS`, `IP_ADDRESS`, `PCI_BUS_ID`, `INSTANCE_ID`, `NAME` or
`OTHER`.
One unit has several names, and the one a framework finds natural is often not
the one a consumer keys on, so the record carries them all and a consumer
matches on whichever it holds. A framework should echo the identifiers it was
dispatched with.

Dispatch and result envelopes may carry a `metadata.snapshots[].targets[].firmware` list of `{component, version,
component_identifier}` entries. The requester supplies it in a dispatch; a
framework may report it but need not echo it. 2.x had no structured firmware,
only test names and tags such as `firmware_validation`.

This is where 2.x's per-host identity went. `hostname` is a `HOSTNAME` and
`resource_id` an `INSTANCE_ID`. `hardware_identifiers` split by what they
identify: a system serial or a NIC's MAC names the node itself, while a GPU's
serial is the `SERIAL_NUMBER` of a GPU target whose `parent_target_identifier`
names that node.

#### `metric` gains evidence, loses criteria

`name` and `value` are unchanged and still required; `unit` is now optional. `pass_criteria` and
`actual_vs_expected` are gone, per above. New:

- `stats` — count, min, max, mean, stddev and percentiles, so a consumer can
  tell a stable measurement from a noisy one that happened to land in the right
  place.
- `evidence` — exactly one of a timestamped `series`, self-contained histogram
  `buckets`, or `artifact_ids` pointing at raw data too large to inline. Kept
  separate from `value` so the number a criterion compares against is never in
  doubt.

A boolean or string metric is a single observation, not a sample, so the schema
rejects `stats` and `evidence` on one.

#### `test_type` moves to `test_entry_point`, per result and open

2.x had a root-level `test_type` closed to `SNST`/`MNST`/`MRST`/`WLST`. 3.0.0
carries it as `test_entry_point.test_type` on each result, alongside the
`reference` that was actually invoked:

```json
"test_entry_point": { "reference": "fast-nccl:single_node", "test_type": "SNST" }
```

Two changes from 2.x. It is **per result**, because one record can carry assays
of different categories and a single root value would have to lie about one of
them. And the vocabulary is **open**, because the categories a framework reports
are its own; a consumer that needs a closed set folds these itself rather than
the contract forcing a vocabulary on every producer.

`test_entry_point` is optional, and both of its fields are required when it
is present — a half-stated entry point is worse than none. A producer may also emit
the category as a lowercase tag for grouping; that is a convenience, not the
contract.

#### `additionalProperties` now defaults to open

2.x closed every object. 3.0.0 leaves them open, so a framework can carry a
field the contract has no name for without waiting for a schema change. The one
exception is `test_execution_parameters`, which stays closed on purpose: those
are the parameters consumers group and compare results by, and letting that
vocabulary drift would quietly break the comparisons.

Frameworks with more to say than the contract has fields for should prefer the
explicit `extension` objects, at the root and per result, which are carried and
never interpreted.

#### Naming conventions applied throughout

A consistency pass settled the patterns the rest of the schema follows:

- **Enum values are UPPERCASE**, all fourteen of them. Previously only
  `verdict.status` was, which made `status: FAIL` sit beside `outcome: fail` for
  the same concept one level down.
- **Every datetime ends in `_at`**: `started_at`, `ended_at`, `decided_at`,
  `expires_at`, and now `error.occurred_at` (was `timestamp`) and
  `evidence.series.occurred_at` (was `at`).
- **Every boolean starts with `is_`**: `is_complete` (was `complete`),
  `error.is_retryable` (was `retryable`), and `verdict.is_retryable` (was
  `should_retry`). The last two share a name on purpose -- one is about a single
  error, the other about the test as a whole.
- **Types are named for what they type**, like the ids: `target_type` (was
  `type`), `artifact_type` (was `type`) and the new `target_id_type`, alongside
  the existing `test_type`.
- **Singular names for singular things**: the definition is `criterion`, not
  `criteria`, since every use holds exactly one.
- **`artifact.location_uri`** was `location`, which collided with the record's
  `location` object describing where hardware physically sits. The two had
  nothing to do with each other and were not even the same type.
- **`evidence.buckets`** was `histogram`: it is an array, and every other array
  has a plural name.
- **`error.extension`** was `context`. `extension` is the name the root and each
  result already use for a producer's own payload.

### Carried forward

- `error` keeps its 2.x category and severity values, uppercased, with its
  fields renamed under the conventions above and `details` dropped.
- `vocabularies/units.json` is carried over as-is.

### Not in this change

The schema and its Go types only. There is no 3.0.0 parser yet, so a 3.0.0
payload passed to `factory.Parse` will validate against this schema and then fail
parser lookup with `ErrUnsupportedVersion`. Storage follows with the parser.

Three things the parser change has to decide:

- **Folding `test_type`.** `screentest_run_summaries.test_type` is one closed
  value per run; 3.0.0 has an open value per result. A consumer has to fold them
  — homogeneous wins, and a mixed record needs a stated floor.
- **Fields with nowhere to go.** `ParsedResult` has no home for
  `correlation_id`, `framework` or `criteria`. Either drop them or
  add columns.
- **Criteria precedence and deduplication.** Filling the existing
  `threshold_min`, `threshold_max`, `expected_value` and `passed` columns means
  collecting the criteria carried by a result's evaluations and choosing among
  several that may address one metric, such as a blocking floor beside an `INFO`
  bar. Because criteria are now repeated rather than shared, the parser also has
  to decide whether to store one row per copy or deduplicate on `criterion_id`,
  and what to do when two copies with one id disagree.

### Left open by the working group

Recorded here so they are not rediscovered: whether `location` should gain a
hall and whether `test_execution_parameters` should open up. The working group
also left open whether `invocation_id` should be a UUID; it is now opaque,
because the requester that minted it owns its shape.
