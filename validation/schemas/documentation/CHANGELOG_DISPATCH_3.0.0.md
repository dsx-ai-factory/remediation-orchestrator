# Changelog for the Dispatch Contract 3.0.0

## Changes from the `result-contract/2.0.0` draft to `dispatch-contract/3.0.0`

The dispatch message is the downward half of the L2/L3 contract: an orchestrator
tells a framework what to run, against what, and where to put the answer. The
test decision record is the upward half. They were drafted months apart, and the
draft predated every naming decision made in
[screen-test-results 3.0.0](CHANGELOG_3.0.0.md). This release brings the two into
one vocabulary and one version number.

### The organising idea

A dispatch and the record it produces describe the same world, so they should
use the same words for it. `target` meant the same thing in both documents and
shared not one field name. A criterion was a rule in both, declared once in a
table here and written out in full over there.

The fix is not a translation layer. `target`, `criterion` and `framework` are now
literally the same files, read by both roots out of the shared `definitions/`
directory. A criterion is one rule in both directions, and which direction it is
travelling shows in a single field: a dispatch names the metric it wants read
with `metric_name`, because nothing has been measured yet, and the record comes
back carrying that metric in full. The schema requires exactly one of the two,
and a dispatch is forbidden from carrying a measurement it has not taken.

### Renamed

| Draft | 3.0.0 | Why |
|---|---|---|
| `result-contract` | `dispatch-contract` | The document dispatches work; the result contract is the other half |
| `target.id` / `.type` / `.parent_id` | `target_identifiers[].target_id` / `target_type` / `parent_target_identifier` | Ids name the entity they identify, as they do throughout 3.0.0. A unit goes by several, so the target lists them all, each typed by `target_id_type` |
| `invocation.id` | `invocation_id` | Same |
| `criteria` (the definition) | `criterion` | It described one rule while the name said many |
| `criteria_ids` | `criteria` | Reference became containment — see below |
| `test_cancel.scope` | `invocation_ids` | Was a string-or-array; see below |

### Uppercased

Every enum: `kind`, `target_type`, `delivery`, `mode`, and the criterion's
`operation` and `level`. `test_type` is open in 3.0.0 rather than an enum, and
its examples are uppercase too. 3.0.0 is uppercase throughout, and the two
contracts now read as one.

One seam is worth calling out. `kind` is uppercase (`TEST_INVOCATION`) while the
body key that matches it stays lowercase (`test_invocation`), because it is a
property name and not a value. The rule to remember is that the body key is the
lowercased `kind`.

### Criteria: reference became containment

The draft declared a `criteria[]` table at the root and had each invocation point
into it by `criteria_ids`. The result schema had the same design and abandoned
it: a rule read six levels away from the thing it judged was a rule nobody read.

Each invocation now carries its criteria in full:

```json
"criteria": [
  { "criterion_id": "nccl.algbw.floor.v1", "metric_name": "algbw",
    "operation": "GE", "limit": 240, "level": "BLOCKING",
    "source": "hardware_owner", "version": "v1.3.0" }
]
```

The root table is gone with the id list. A dispatch criterion carries no
`test_name`: its position inside the invocation already settles which test it
applies to, the same reasoning that removed `test_name` from the result's
criterion.

`resolved_from` is excluded on a dispatch criterion, and the schema enforces the
exclusion. It is the framework's acknowledgement of which layer's bar actually
applied, stamped on the way back. A requester never sets it.

### Cancel names what it cancels

The draft's `scope` was one field holding either the literal string `"run"` or
an array of invocation ids. Two shapes in one slot meant a typed consumer had to
sniff the JSON before it could unmarshal, and the sentinel sat in the same
position as the data, so an invocation genuinely named `RUN` would have been
ambiguous.

It is now a plain `invocation_ids` array, required. A cancel always says exactly
what it stops, and the requester minted every id in the `TEST_INVOCATION`, so it
has them to hand. Stopping a whole run means naming its invocations rather than
relying on a magic value — and nothing can drop the list and accidentally cancel
everything.

### Objects are open

All nine objects in the draft were closed. 3.0.0 is open by default, so a
framework can carry a field the orchestrator has not learned about yet without
the message being rejected outright. The cost is that a misspelling survives
validation: a capture written with `deliver` rather than `delivery` validates,
and the framework silently chooses the delivery itself. This is the same
trade the result schema made, and the same one that makes `framework_options`
and `framework_config` possible at all.

### Discriminated by `kind`

`schema_name` is dropped, as it was in the result. Identity is `$id` plus the
`schema_version` const, and `kind` is the document's own discriminator. Four
`if`/`then` guards enforce that exactly one body is present and that it matches
the `kind`; `TEST_STATUS` carries no body and is checked to carry none.

## What is not wired

**No bundling genrule and no Go embed.** `EmbeddedSchemaLoader.LoadSchema` keys
on the version string alone, and `3.0.0_bundled.json` is already the result
bundle. Giving the dispatch one means threading a document type through the
loader, the validator cache and `factory.go`, and nothing in Go consumes dispatch
messages yet. Bazel validates the examples; the embed waits for a caller. The
3.0.0 result schema landed in the same intermediate state, ahead of its parser.

One consequence to know about rather than fix: `factory.Parse` sniffs only
`schema_version`, so a dispatch message fed to the results ingest would validate
against the results bundle and route to the v3 results parser. No caller can do
this today, but sharing a version number makes the confusion possible where
differing versions previously prevented it.
