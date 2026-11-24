# Contracts 3.0.0 — dispatch, test decision, policy and fitness decision

Two halves of one agreement between an orchestrator (L3) and a test framework
(L2). `dispatch_message_schema.json` goes down: run this, against these units,
judged by these rules, and put the answer here.
`screen_test_results_schema.json` comes back up.

The test decision record is the contract by which a framework reports what it
measured and what it concluded. A record says a measurement over these units
held or did not, and a measurement over eight of them says nothing about any one
of the eight. Whether a node is fit to return to service is composed by the
consumer, from this record and everything else it knows.

Two more documents write that composition down. `fitness_policy_schema.json` is
the rules L3 applies, and `fitness_decision_record_schema.json` is what applying
them to the records about one subject concluded: fit or not for a stated
purpose, or not yet known, with every requirement and every result it read.

Start with [`ontology_results.mmd`](ontology_results.mmd) for the record diagram
and [`ontology_dispatch.mmd`](ontology_dispatch.mmd) for the dispatch one, then
the [record changelog](../documentation/CHANGELOG_3.0.0.md) for what changed
from 2.1.0 and why. The policy and the fitness decision have
[`ontology_policy.mmd`](ontology_policy.mmd) and
[`ontology_fitness.mmd`](ontology_fitness.mmd).

## Layout

```
screen_test_results_schema.json      the record envelope    ($id screen-test-results/3.0.0)
dispatch_message_schema.json         the dispatch envelope  ($id dispatch-contract/3.0.0)
fitness_policy_schema.json           the policy             ($id fitness-policy/3.0.0)
fitness_decision_record_schema.json  the fitness decision   ($id fitness-decision-record/3.0.0)
definitions/                         one file per type, referenced by $id, shared across the roots
vocabularies/units.json              carried over from 2.1.0
examples/results/                    six records, all validated in CI
examples/dispatch/                   five messages, all validated in CI
examples/policy/                     five policies, all validated in CI
examples/fitness/                    ten decisions, all validated in CI
ontology_*.mmd                       one diagram per root, generated, as mermaid
```

From this version directory, one generator run writes every diagram: `python3 gen_ontology.py`. Each root gets
a diagram of the definitions that root can reach, so none shows another
contract's types as orphans.

Shared definitions are the point of putting the contracts in one directory: they
cannot be copies, so they cannot drift. `target.json` is a test's target in the record
and the dispatch, and the subject and its members in a fitness decision. `criterion.json` is one rule in all four,
and the direction shows in one field: going down it names the metric it will
read, coming back it carries the metric it did read. A policy writes its
criteria the going-down way, because they are what a dispatch carries, and a
fitness decision carries them back the other way. `requirement.json` is the same
object in a policy and in the decision that applied it.

The directory name says nothing about which contract; `$id` carries that.

## The six record examples

| File | What it covers |
|---|---|
| `minimal.json` | The smallest valid record: one in-flight test, no metrics, no verdict |
| `veracity_snst.json` | Per-node fan-out over nodes named by hostname and serial number, one criterion repeated across three results, artifacts and metric evidence |
| `veracity_mnst_bisection.json` | A group failure bisected down to one node, ending in a result over that node alone carrying the framework's view of it |
| `valid8.json` | A pytest adapter: boolean metrics with `unit: "1"`, a warning-level criterion, and a skipped test as `SKIPPED` with no status and no timestamps |
| `veracity_snst_errored.json` | A test that never reached measurement: `ERRORED` with no metrics, an `error`, a retryable verdict and the job log as an artifact |
| `veracity_snst_retry.json` | The retry of that test, naming the record it retries in `retry_record_ids`, and passing |

## The five dispatch examples

| File | What it covers |
|---|---|
| `test_invocation.json` | Two invocations over three nodes named by hostname and serial number, criteria contained per invocation, a full `capture` |
| `test_invocation_minimal.json` | The smallest valid dispatch: one invocation, one node, no criteria, no framework and no capture |
| `test_cancel.json` | Cancelling one invocation of a run, gracefully |
| `test_status.json` | A poll, which carries no body at all |
| `command.json` | An out-of-band framework command against a rack |

## The five policies

| File | What it covers |
|---|---|
| `node_return_to_service.json` | Return to service for one node: single-node NCCL under `ALL_PASS`, multi-node NCCL under `ANY_PASS` over every group the node ran in, and the bisection's conclusion read with `SUBJECT_ALONE` under `ALL_PASS` with `min_results: 0` |
| `node_acceptance.json` | A customer's acceptance bar: a criterion of its own on top of the framework's, a stricter multi-node reading trialled at `WARNING`, and a GPU thermal check from a second framework |
| `domain_screen.json` | An 18-node domain: at least 16 nodes fit under `AT_LEAST`, each node judged by the node requirements written inline, and a domain check read with `SUBJECT_ALONE` |
| `domain_screen_pair.json` | The same shape for a two-node domain, where one fit node is enough |
| `domain_screen_racks.json` | A domain judged by its racks and each rack by its nodes, with the rack and node requirements nested inline |

## The fitness decisions

The node decisions below read the records above. The domain decisions read records of their own, and carry each node's decision inline.

| File | Subject, policy | Verdict | What it covers |
|---|---|---|---|
| `fit.json` | n-01, return to service | `FIT` | Two of the four groups n-01 ran in failed, and `ANY_PASS` reads that as the groups missing, not n-01. Nothing ran over n-01 alone, which `min_results: 0` accepts |
| `not_fit.json` | n-03, return to service | `NOT_FIT` | A framework `FAIL` that the framework marked not retryable |
| `not_fit_isolated.json` | n-07, return to service | `NOT_FIT` | No passing group, and a failed conclusion over n-07 alone. Single-node NCCL never ran on n-07; the failure outranks the gap |
| `unknown.json` | n-04, return to service | `UNKNOWN` | An `ERRORED` run counts neither way, so the requirement is short of evidence rather than failed |
| `fit_after_retry.json` | n-04, return to service | `FIT` | The retry stands in for the run that errored. A later decision than `unknown.json`, about the same node |
| `domain_fit.json` | d1, domain screen | `FIT` | 16 of 18 nodes fit. d1-17's latest multi-node run failed and d1-18 has not been tested, which `AT_LEAST` tolerates |
| `domain_not_fit.json` | d1, domain screen | `NOT_FIT` | Three nodes not fit, so 16 is out of reach |
| `domain_unknown.json` | d1, domain screen | `UNKNOWN` | 15 nodes fit and two not. d1-16's single-node screen errored, and it might have been the 16th |
| `pair_domain_fit.json` | pa, pair domain screen | `FIT` | One of two nodes fit, which is enough |
| `domain_racks_fit.json` | dr, rack domain screen | `FIT` | Both racks fit. dr-r1-n2 failed its single-node screen, but one fit node is enough for its rack |

## Reading a dispatch

`kind` is the discriminator, and the body key is the lowercased `kind`. Each
invocation carries the criteria it will be judged by in full, rather than
pointing at a table — the same containment the record uses, so the rule a
requester sent down and the rule a framework reports back are the same object.

`capture` is optional. When present it says where the artifacts go, and
`output_sink` is where Remediation Orchestrator's presigned POST target belongs.
A framework that owns its own result destination needs none, and the record it
returns carries the storage links that matter.

[`ontology_dispatch.mmd`](ontology_dispatch.mmd) has the diagram.

## Reading a record

`output_location` is optional. When present it is the root the framework put
its output under, which can hold more than the artifacts the record lists. The
destination may come from the dispatch's `capture` or from the framework's own
configuration, so the record is where a requester that named no sink finds out
where the files went. It is a plain URI and never carries credentials.

`location.pool` is optional. When present it names the group of machines the
tests were scheduled onto: `{"type": "SLURM_CLUSTER", "name": "<ClusterName>"}`
for a Slurm cluster, or `{"type": "K8S_NODE_POOL", "name": "<cluster>/<node pool>"}`
for a Kubernetes node pool, whose name carries its cluster because pool names
repeat across clusters. It sits beside the physical `site`, `region`,
`datacenter` and `availability_zone`. Remediation Orchestrator keeps it with each
record and filters records by its name.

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

Dispatches and results may include `metadata.snapshots`. Each snapshot represents
one collection and requires its own RFC 3339 `collected_at`. All observations
in that snapshot share this time. Producers can append partial observations
from separate tools, including repeated observations of the same component.
Array order does not establish freshness or precedence.

An optional `collector` identifies the tool that gathered the snapshot. Supply
a stable `name` and, if useful, a `description` of how it gathered the data.

Within a snapshot, `execution.software` describes the execution environment.
Each entry in `targets` identifies a unit with `target` and can list its
installed `software` as name/version pairs.

Each target entry may list the `firmware` its unit runs, one entry per component,
with a `component_identifier` naming the instance for components a node carries
several of, such as `GPU_VBIOS`. A requester supplies it in a dispatch from its
own inventory. A framework may report firmware it found, but it does not need to
collect firmware or echo the dispatched list, because the dispatch is published
alongside the record. For platform firmware reported by class, use `FW_CLASS`
with the reported class GUID. For GPU GSP and InfoROM versions, use the
specific firmware component and identify the GPU by its PCI bus ID or serial.
A component instance appears at most once per target in a snapshot;
validators enforce that outside the schema.

## Reading a policy

A unit is anything with identifiers, such as a node, a rack or a domain. Target,
subject and member are roles a unit plays: a target is what a test ran over, a
subject is what a fitness decision judges, and a member is a unit inside a subject.

A policy is a list of requirements, written by whoever has the authority to set
the bar, and versioned so a past decision can be read against the policy as it
stood. Each requirement says four things:

- `test`: which results count, by test name and optionally test case, with
  `catalog_id` naming the test catalog the test comes from.
- `target_match`: how a result's targets must relate to the subject.
  `SUBJECT_INCLUDED` counts every result the subject took part in, alone or in a
  group. `SUBJECT_ALONE` counts only results over the subject by itself, which is
  how a framework's own conclusion about the subject is read.
- `rule`: how the selected results add up.
- `level`: whether a miss decides the verdict. `BLOCKING` gates; `WARNING` and
  `INFO` are recorded without gating.

A member requirement has `members` in place of `test` and `target_match`: the
requirements each member of the subject is judged by, written inline, such as a
domain's nodes. Its rule counts the members' verdicts. A member requirement can
nest, so a domain is judged by its racks and each rack by its nodes, but it is
always written out in the one policy, and the decision in the one record.

Optional `criteria` are bars of the policy's own, in the form a dispatch carries.
The deciding layer sends them down with the tests it dispatches and judges each
result by the verdict that comes back. It never applies them itself, so a
decision reads verdicts and nothing else.

## How a decision is reached

1. **Gather.** The deciding layer chooses the records, typically those of the run
   it commissioned. A retry stands in for the record it retries, for each
   requirement and subject. A record that does not match its schema yields only
   `INCONCLUSIVE` evidence. One whose results cannot be read at all, such as an
   `is_complete` that is not a boolean, is refused rather than guessed at, because
   nothing says which units its results are about.
2. **Select.** A result, nested ones included, is evidence for a requirement when
   its test name and test case match `test` and its targets relate to the subject
   as `target_match` says. A target is the subject when it has the same
   `target_type`, agrees with it on at least one identifier type the two share, and
   disagrees on none. A reused hostname on a swapped board is not the subject,
   because the serial numbers disagree. A member is matched the same way. A target
   the invocation its result answers (by `invocation_id`) also named is matched as
   carrying the identifiers that invocation gave it, when exactly one of the
   invocation's units agrees with it, so a result naming a unit only by hostname
   still counts for the unit its run dispatched by serial number. A result with no
   `invocation_id`, or one whose dispatch was not kept, is matched as written. The evidence then lists the result's
   `targets` as they were matched. Under
   `select: LATEST` the one result that counts is the one that ended last, by
   `ended_at` or else `verdict.decided_at`. A result whose time cannot be read,
   which only a record that does not match its schema can carry, is taken as the
   latest, so it counts as `INCONCLUSIVE`.
3. **Classify.** Each result counts as one of three things, by the first row that
   applies:

   | The result | Counts as |
   |---|---|
   | is `ERRORED`, `SKIPPED` or `CANCELLED` | `INCONCLUSIVE` |
   | has the verdict `FAIL` | `FAIL` |
   | has the verdict `PASS` | `PASS` |
   | completed with no status | `INCONCLUSIVE` |

4. **Apply the rule.** Each kind is defined by what each outcome demands of the
   evidence. This table is the definition, checked where decisions are stored:

   | | `ALL_PASS` (`m` = `min_results`, default 1) | `ANY_PASS` | `AT_LEAST` (`p` = `min_pass`) |
   |---|---|---|---|
   | `NOT_MET` | any `FAIL` | at least one entry, all `FAIL` | any `FAIL`, and fewer than `p` entries that are not `FAIL` |
   | `INSUFFICIENT` | no `FAIL`, and any `INCONCLUSIVE` or fewer than `m` | no `PASS`, and any `INCONCLUSIVE` or none | otherwise |
   | `MET` | all `PASS`, at least `m` | any `PASS` | at least `p` `PASS` |

5. **Decide.** Only `BLOCKING` requirements count, in a fixed precedence:
   `NOT_FIT` for a requirement not met, then `UNKNOWN` for a requirement short of
   evidence, then `FIT`. `UNKNOWN` is never folded into `NOT_FIT`, because a test
   that could not run says nothing against the subject.

A decision is taken once the tests it reads have finished, so no result it reads
is still in flight.

Over group results, the rule kind is the policy's statement of what a group says
about one node in it. `ANY_PASS` lets one passing group clear a node, since a failing
group says the group missed, not which node did. `ALL_PASS` holds a node back
for any failing group. A framework's conclusion about the node itself, such as
the one a bisection ends in, is a requirement of its own: `SUBJECT_ALONE` under
`ALL_PASS` with `min_results: 0`, because a node the framework found nothing
against has no such result. Under `ANY_PASS`, one `INCONCLUSIVE` result is enough
to keep the requirement from being `NOT_MET`, even if every other result failed.
The outcome is `INSUFFICIENT`, because the result that could not run might have
passed.

### Adding a rule kind

A kind is a value of `rule.kind`. Its parameters go in `rule.json`, allowed for
that kind alone, the way `min_results` is allowed only for `ALL_PASS`. Its meaning
goes in the table above as one condition per outcome, each stating what that
outcome demands of the evidence. Write the three conditions so no two can hold at
once, and the outcome follows from the evidence. A new way of choosing results,
rather than of adding them up, goes beside `target_match` instead.

## Reading a fitness decision

`fitness_verdict` is the answer and `assessments` is why. Each assessment names
its requirement by `requirement_id`, read from the policy the decision names, and
lists every piece of evidence the requirement selected with what it counted as. A
test requirement's evidence is in `result_evidence`; a member requirement's is in
`member_evidence`, one entry per member holding that member's assessments and
what the member counts as.

A `result_evidence` entry names its result with `test_results_record_id` and
`test_results_result_id`, the result's `result_id` in that record, and pins the
record with `test_results_content_hash`, so the decision can be derived again from the store
alone. It records only what the result counted as; the result's status and
execution state are read from its record. A result a retry replaced has no entry; the record
holding the retry names it in `retry_record_ids`.

A decision is never edited. A re-run produces a new decision about the same
subject.

A field that refers to another kind of document carries that document's name
as its prefix: `test_results_record_id` points at a test decision record,
and `fitness_policy_schema_policy_id` at a policy. A reader never has to guess
which kind of document an id belongs to. An id without a prefix, such as
`record_id`, belongs to the fitness decision record itself.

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

A fitness decision reaches into other documents too, so these are checked where
decisions are stored:

- every `result_evidence` entry's record exists with the content hash the entry gives,
  entries citing one record agree on that hash, and each
  `test_results_result_id` names a result in its record
- the assessments name the requirements of the named `policy_version`, one per
  requirement and in its order, and `requirement_id`s are unique across a policy,
  nested requirements included
- each `requirement_outcome` follows from its evidence under its rule kind, as
  the table in step 4 defines
- the verdict follows the precedence in step 5, and a member's `counted_as` the
  same precedence over its own assessments
- `subject.target_type` equals the policy's `subject_type`
- each `result_evidence` entry's `counted_as` follows from its result's verdict,
  as the table in step 3 defines
- the evidence is complete: every result the rules select, and nothing else
- a `min_results` above 1 and an `AT_LEAST` `min_pass` are met

The schema checks the necessary half of the rest: a `NOT_MET` has a `FAIL` entry, and a `NOT_FIT` or a member counted as
`FAIL` has a `NOT_MET` requirement. Unlike a framework's status, the rules
belong to the contract, so checking them at the store re-implements no
framework's judgment.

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

Run these commands from the Remediation Orchestrator root (`remediation-orchestrator/` in the monorepo).

```bash
# All examples, in CI
bazel test //validation/schemas:validate_all_schemas

# Just this version
bazel test //validation/schemas/3.0.0:validate_results_examples
bazel test //validation/schemas/3.0.0:validate_dispatch_examples
bazel test //validation/schemas/3.0.0:validate_policy_examples
bazel test //validation/schemas/3.0.0:validate_fitness_examples

# One file, by hand
bazel run //validation/schemas/tools/validate_schema -- \
  $PWD/validation/schemas/3.0.0/screen_test_results_schema.json \
  $PWD/path/to/record.json
```

## Regenerating the diagram

From the same Remediation Orchestrator root:

```bash
python3 validation/schemas/3.0.0/gen_ontology.py
```

That writes one diagram per root: `ontology_results.mmd`, `ontology_dispatch.mmd`,
`ontology_policy.mmd` and `ontology_fitness.mmd`. Nothing needs pasting by hand.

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
message, the policy or the fitness decision yet. There is no parser, so a 3.0.0
payload validates and then fails parser lookup with `ErrUnsupportedVersion`. The
parser follows separately. Nothing applies a policy yet either: the fitness
examples follow the rules above from the policy and record examples beside them.
