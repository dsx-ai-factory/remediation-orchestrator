# Contracts 3.0.0 — the dispatch message and the test decision record

Two halves of one agreement between an orchestrator (L3) and a test framework
(L2). `dispatch_message_schema.json` goes down: run this, against these units,
judged by these rules, and put the answer here.
`screen_test_results_schema.json` comes back up.

The test decision record is the contract by which a framework reports what it
measured and what it concluded. A record says a measurement over these units
held or did not, and a measurement over eight of them says nothing about any one
of the eight. Whether a node is fit to return to service is composed by the
consumer, from this record and everything else it knows.

Start with [`ontology_results.mmd`](ontology_results.mmd) for the record diagram
and [`ontology_dispatch.mmd`](ontology_dispatch.mmd) for the dispatch one, then
the changelogs for what changed and why:
[record](../documentation/CHANGELOG_3.0.0.md) from 2.1.0,
[dispatch](../documentation/CHANGELOG_DISPATCH_3.0.0.md) from the draft.

## Layout

```
screen_test_results_schema.json   the record envelope   ($id screen-test-results/3.0.0)
dispatch_message_schema.json      the dispatch envelope ($id dispatch-contract/3.0.0)
definitions/                      one file per type, referenced by $id, shared by both roots
vocabularies/units.json           carried over from 2.1.0
examples/results/                 four records, all validated in CI
examples/dispatch/                five messages, all validated in CI
ontology_results.mmd              the record diagram, generated, as mermaid
ontology_dispatch.mmd             the dispatch diagram, generated, as mermaid
```

One generator run writes both sets: `python3 gen_ontology.py`. Each root gets a
diagram of the definitions that root can reach, so neither shows the other
contract's types as orphans.

`target.json`, `criterion.json` and `framework.json` are read by both roots.
That is the point of putting the two contracts in one directory: they cannot be
copies, so they cannot drift. A criterion is the same rule in both directions,
and the direction shows in one field: going down it names the metric it will
read, coming back it carries the metric it did read.

The directory name says nothing about which contract; `$id` carries that.

## The four examples

| File | What it covers |
|---|---|
| `minimal.json` | The smallest valid record: one in-flight test, no metrics, no verdict |
| `veracity_snst.json` | Per-node fan-out over nodes named by hostname and serial number, one criterion repeated across three results, artifacts and metric evidence |
| `veracity_mnst_bisection.json` | A group failure bisected down to one node, ending in a result over that node alone carrying the framework's view of it |
| `valid8.json` | A pytest adapter: boolean metrics with `unit: "1"`, a warning-level criterion, and a skipped test as `SKIPPED` with no status and no timestamps |

## The five dispatch examples

| File | What it covers |
|---|---|
| `test_invocation.json` | Two invocations over three nodes named by hostname and serial number, criteria contained per invocation, a full `capture` |
| `test_invocation_minimal.json` | The smallest valid dispatch: one invocation, one node, no criteria and no framework |
| `test_cancel.json` | Cancelling one invocation of a run, gracefully |
| `test_status.json` | A poll, which carries no body at all |
| `command.json` | An out-of-band framework command against a rack |

## Reading a dispatch

`kind` is the discriminator, and the body key is the lowercased `kind`. Each
invocation carries the criteria it will be judged by in full, rather than
pointing at a table — the same containment the record uses, so the rule a
requester sent down and the rule a framework reports back are the same object.

`capture` is the half that says where the answer goes, and `output_sink` is
where Remediation Orchestrator's presigned POST target belongs. It has no counterpart on the way
back, because it is the one thing only the requester can know.

[`ontology_dispatch.mmd`](ontology_dispatch.mmd) has the diagram, and
[the dispatch changelog](../documentation/CHANGELOG_DISPATCH_3.0.0.md) has what
changed from the draft and why.

## Reading a record

Two things live in two separate places, on purpose:

- `results[].metrics` — what was measured.
- `results[].verdict` — what came of applying the rules to that test. Each
  evaluation carries the rule it applied, in full.

A metric describes the units its result ran over, taken together, so a record
does not say which of eight nodes was the bad one. A framework that does know
says so the same way it says everything else: a result whose `targets` is that
one unit, carrying its view as a metric and a verdict. A view is evidence like
any other, read by a criterion and carried in a verdict, rather than a separate
kind of claim the consumer has to learn to read.

So to find out why a test failed, read its `verdict.evaluations`: each one holds
the criterion it applied, the metric that criterion read, and the outcome, and
nothing needs looking up elsewhere. The trade is duplication — one bar applied
across many tests is written out in each of them, and the metric a criterion
judged appears both there and in the result's `metrics`. That is bought
deliberately: a check that names its metric rather than carrying it is a
reference nothing can validate, and a check whose metric has gone missing reads
as evidence. `criterion_id` is the same in every copy, which is
how you group them and how you spot copies that have drifted apart.

A target lists every identifier its unit goes by in `target_identifiers`, each
typed by `target_id_type`, so a consumer matches a unit on whichever identifier
it already holds, be it a hostname or a serial number. A framework should echo
the identifiers it was dispatched with, which lets a requester match on its own.

## What the schema cannot check

JSON Schema cannot express a reference by id or by name, so these are ingestion's
job and none of them can be allowed to dangle:

- `artifact_ids`, wherever they appear, resolve into `artifacts`
- `result_id` is unique within the record, nested results included
- copies of a criterion sharing a `criterion_id` agree with each other

It also cannot check that `verdict.status` agrees with the evaluations listed
beneath it. A producer can in principle claim `PASS` over a failed `BLOCKING`
evaluation. That is a deliberate trust boundary — re-deriving the status here
would mean re-implementing every framework's judgment — and it is worth checking
at ingestion.

## Conventions

The schema allows more than one shape for each of these, so every test framework
follows the same one and records from different frameworks line up.

**A test with no bar.** A test that runs without criteria, such as a smoke test
or a new test whose floors are not set yet, still reports what it measured, if
only its `exit_code`. Its verdict has `execution_state: COMPLETED` and no
`status`. A completed test without a status is unjudged, and a consumer reads it
as neither a pass nor a failure. Do not invent a criterion to earn a status: a
test framework whose real bar is a clean exit states it as a criterion on
`exit_code` (`EQ` `0`), and the test then carries a status like any other.

**A curve.** One result carries the whole curve, and each size point is its own
metric on it, named `<metric>@<message_size_bytes>`:

```json
"metrics": [
    { "name": "busbw@1073741824", "value": 352.4, "unit": "GB/s" },
    { "name": "busbw@2147483648", "value": 361.9, "unit": "GB/s" }
]
```

Each point with a bar gets its own criterion, so floors can differ by size, and a
point without one is still reported, with no criterion. The verdict fails if any
`BLOCKING` point misses. A dispatch sends per-point floors as criteria whose
`metric_name` is the point's name. `test_execution_parameters.message_size_bytes`
is for a result measured at a single size.

## Validation

```bash
# All examples, in CI
bazel test //validation/schemas:validate_all_schemas

# Just this version
bazel test //validation/schemas/3.0.0:validate_results_examples
bazel test //validation/schemas/3.0.0:validate_dispatch_examples

# One file, by hand
bazel run //validation/schemas/tools/validate_schema -- \
  $PWD/validation/schemas/3.0.0/screen_test_results_schema.json \
  $PWD/path/to/record.json
```

## Regenerating the diagram

```bash
python3 validation/schemas/3.0.0/gen_ontology.py
```

That writes `ontology_results.mmd` and `ontology_dispatch.mmd`, both from one
graph model. Nothing needs pasting by hand.

The generator also writes an `ontology_*.excalidraw` scene beside each one, laid
out with arrows bound to their boxes, for anyone who wants to open or edit the
diagram. Those are gitignored: the scenes are large generated JSON that reviews
as noise, while the mermaid diffs readably and renders on GitLab. Run the script
to get them.

The generator reads the schema files, so the containment edges stay honest,
including objects defined inline rather than referenced. The by-name and by-id
edges are listed explicitly in the script, because nothing in the schema records
them.

## Status

Schema and Go types. `types.go` types the record; nothing types the dispatch
message yet. There is no parser, so a 3.0.0 payload validates and then fails
parser lookup with `ErrUnsupportedVersion`. The parser follows separately.
