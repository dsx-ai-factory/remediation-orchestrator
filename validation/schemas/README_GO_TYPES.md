# Go types for screen test result schemas

Canonical types live in **versioned directories**: `1.0.2/types.go` (package **v1**), `2.0.0/types.go` (package **v2**). Package names are version-agnostic; the **import path** carries the schema version.

**Import:** `github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/1.0.2` and `github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/2.0.0`. Use `v1.*` and `v2.*` (or an alias if your package is also named v1/v2). Do not duplicate type definitions elsewhere.

- **Version constants:** `v1.SchemaVersion`, `v2.SchemaVersion200`.
- **Validation:** [validator](validator/) — `validator.NewValidator(validator.NewEmbeddedSchemaLoader())` and `Validator.Validate(data, version)` for all schema versions.

Run the following Bazel command from the Remediation Orchestrator root (`remediation-orchestrator/` in the monorepo).

**When updating:** After schema or `types.go` changes, run `bazel test //validation/schemas:validate_all_schemas` and parser/validation tests. Update the matching `types.go` and this doc for intentional mismatches.

---

## Intentional type/schema differences

- **1.0.2:** `results` and `extended_results` are `map[string]json.RawMessage`; root `DateTime` is `int64`; `NodesList` unmarshals array or comma-separated string; `TestSuite.Command` is `json.RawMessage`.
- **2.0.0:** Timestamps as `string`; optional root fields as `json.RawMessage`; one `PerHostResult` for both `host_results` and `per_host_results`; `Metric.Value` as `json.RawMessage`.
