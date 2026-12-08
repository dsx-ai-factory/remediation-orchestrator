# Screen Test Results JSON Schemas

JSON Schema definitions for GPU cluster validation test results. Schemas are versioned for compatibility.

## Schema versions

| Version | Directory | Status | Format |
|---------|-----------|--------|--------|
| **3.0.0** | [3.0.0/](3.0.0/) | Schema landed, no parser yet | test decision record (L2 to L3 contract) |
| **2.1.0** | [2.1.0/](2.1.0/) | Production-ready | screen_test_results.json (test-produced) |
| **2.0.0** | [2.0.0/](2.0.0/) | Production-ready | screen_test_results.json (test-produced) |
| **1.0.2** | [1.0.2/](1.0.2/) | Production | combined_results.json (aggregated by Remediation Orchestrator) |
| **1.0.1** | [1.0.1/](1.0.1/) | Superseded by 1.0.2 | combined_results.json |

**1.0.2** — Added `failed_members` vs 1.0.1. Remediation Orchestrator aggregates wfrun metadata; artifact paths as keys; extended_results for MNST.
**2.0.0** — Self-describing, universal structure; test_definition, execution_summary, results; multi-host and iteration support.
**2.1.0** — `cluster_id` optional and deprecated; new `producer` object. Any valid 2.0.0 payload is valid after bumping `schema_version`.
**3.0.0** — Full rewrite as the test decision record. Evidence and conclusions are kept apart: metrics record what was measured, and a per-result `verdict` records what came of applying the criteria, each evaluation carrying the rule it applied in full. Not backward compatible with 2.x.

### Per-version links

- **1.0.2**: [Guide](1.0.2/README.md) · [Schema](1.0.2/screen_test_results_schema.json) · [Field reference](1.0.2/SCHEMA_REFERENCE.md) · [Examples](1.0.2/examples/)
- **1.0.1**: [Guide](1.0.1/README.md) · [Schema](1.0.1/screen_test_results_schema.json) · [Field reference](1.0.1/SCHEMA_REFERENCE.md) · [Examples](1.0.1/examples/)
- **2.0.0**: [Guide](2.0.0/README.md) · [Schema](2.0.0/screen_test_results_schema.json) · [Field reference](2.0.0/SCHEMA_REFERENCE.md) · [Examples](2.0.0/examples/)
- **2.1.0**: [Guide](2.1.0/README.md) · [Schema](2.1.0/screen_test_results_schema.json) · [Field reference](2.1.0/SCHEMA_REFERENCE.md) · [Examples](2.1.0/examples/)
- **3.0.0**: [README](3.0.0/README.md) · [Schema](3.0.0/screen_test_results_schema.json) · [Ontology](3.0.0/ontology_results.mmd) · [Changelog](documentation/CHANGELOG_3.0.0.md) · [Examples](3.0.0/examples/results/)
- **3.0.0 dispatch**: [Schema](3.0.0/dispatch_message_schema.json) · [Ontology](3.0.0/ontology_dispatch.mmd) · [Examples](3.0.0/examples/dispatch/)
- **3.0.0 fitness policy**: [Schema](3.0.0/fitness_policy_schema.json) · [Ontology](3.0.0/ontology_policy.mmd) · [Examples](3.0.0/examples/policy/)
- **3.0.0 fitness decision**: [Schema](3.0.0/fitness_decision_record_schema.json) · [Ontology](3.0.0/ontology_fitness.mmd) · [Examples](3.0.0/examples/fitness/)

### Version naming and layout

Result schema files are named **`screen_test_results_schema.json`**.  
Path: `validation/schemas/<version>/screen_test_results_schema.json`.

Each version directory includes `screen_test_results_schema.json` and `examples/`. Available guides and field references are linked above.

From 3.0.0 the version directory holds **four contracts**, not one. The result
schema is joined by `dispatch_message_schema.json`, the downward half of the same
L2/L3 agreement, and by L3's own `fitness_policy_schema.json` and
`fitness_decision_record_schema.json`: the rules L3 applies to records, and what
applying them to one subject concluded. They share one version number and one set
of files under `definitions/`. `target` and `criterion` are read by several roots
rather than copied, which is what keeps them from drifting apart again.

The directory path says `3.0.0` and nothing about which contract; `$id` carries
that. The result is `screen-test-results/3.0.0`, the dispatch is
`dispatch-contract/3.0.0`, the policy is `fitness-policy/3.0.0` and the fitness
decision is `fitness-decision-record/3.0.0`.

### Characteristics

- **1.0.x**: Remediation Orchestrator aggregates wfrun metadata; artifact paths as keys; test-specific extended_results; typical size 285 KB–1.4 MB.
- **2.0.0**: Self-describing (units, criteria included); one parser for all tests; clear separation of test_definition, execution_summary, results; multi-host and iteration support.
- **3.0.0**: Each pass/fail rule is an explicit criterion carried by the evaluation it produced, rather than an implicit `pass_criteria` blob on the metric; typed targets rather than hostnames; a `verdict` that separates whether the test met its bar from whether the infrastructure ran at all; objects open by default.

## Go types and validation

See [README_GO_TYPES.md](README_GO_TYPES.md) for import paths and usage. Summary:

- **Types:** Import `validation/schemas/1.0.2`, `validation/schemas/2.0.0` and `validation/schemas/3.0.0` (packages are named **v1**, **v2** and **v3**). The 2.0.0 types are canonical for the whole 2.x family. The 3.0.0 types cover the test decision record, the fitness policy and the fitness decision record; nothing types the dispatch message yet.
- **Validation:** [validator](validator/) — JSON Schema validation for all versions; run `bazel test //validation/schemas:validate_all_schemas` to validate examples.

### Validation commands

Run these commands from the repository root.

```bash
# Validate all schema examples
bazel test //validation/schemas:validate_all_schemas

# Single version
bazel test //validation/schemas/1.0.2:validate_examples
bazel test //validation/schemas/2.0.0:validate_examples
bazel test //validation/schemas/2.1.0:validate_examples
bazel test //validation/schemas/3.0.0:validate_results_examples
bazel test //validation/schemas/3.0.0:validate_dispatch_examples
bazel test //validation/schemas/3.0.0:validate_policy_examples
bazel test //validation/schemas/3.0.0:validate_fitness_examples
```

Manual validation: `bazel run //validation/schemas/tools/validate_schema -- path/to/schema.json path/to/data.json`

### Validation tools

- **Go validator** (`tools/validate_schema/`): uses `github.com/santhosh-tekuri/jsonschema/v6`; sub-second for typical files (e.g. 1.4 MB).
- **Bazel**: `//validation/schemas:validate_all_schemas` and per-version `validate_examples` targets run validation on all examples.

The Go validators default to draft-07 and enforce formats such as `date-time`.
The embedded validator accepts only self-contained schema bundles and rejects
external references; the CLI also supports local modular schemas.

The migration to `jsonschema/v6` changes validation message wording and some
`SchemaError.Type` values, such as `string_gte` to `min_length`. Embedded
validation errors are sorted by JSON pointer path. Required members retain
`required` errors pointing to the missing member; `anyOf` and `oneOf` each
produce one violation instead of listing every branch failure.

## Docs

- [2.0.0 changelog](documentation/CHANGELOG_2.0.0.md)

---

**Current production:** 1.0.2 · **Previous:** 1.0.1 · **Next release:** 2.0.0
