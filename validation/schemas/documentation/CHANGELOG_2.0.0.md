# Changelog for Schema 2.0.0

## Major Changes from 1.0.1 to 2.0.0

### Breaking Changes

#### 1. Results Structure Change

**1.0.1**: Results organized by artifact paths as keys

```json
"results": {
  "artifacts/runs/.../results.json": {
    "result": "PASS",
    "category": "HEALTH"
  }
}
```

**2.0.0**: Results in structured tests array

```json
"results": {
  "tests": [
    {
      "test_name": "healthcheck",
      "status": "PASS"
    }
  ]
}
```

**Reason**: Eliminates path overhead, enables DRY principles, clearer structure

#### 2. Field Renames

- `id` → `test_id`
- `date_time` (Unix timestamp) → `timestamp` (ISO 8601)
- `passed` (boolean) → `result_summary.overall_status` (enum)
- `workflow` → `test_definition.uri`
- `members`/`member_names` → `environment.hosts[]`

#### 3. New Required Fields

- `schema_version`: Explicit version ("2.0.0")
- `cluster_id`: Multi-cluster identification
- `test_type`: Explicit test type (SNST, MNST, MRST, WLST)
- `result_summary`: Fast orchestration decisions
- `execution_summary`: Execution tracking
- `environment`: Host information

#### 4. Optional Fields

- `test_definition`: Structured test reference (optional until a test registry is available)

### Major Additions

#### Artifact-Test Correlation

Tests can now correlate with the artifacts they produce using unique identifiers:

**Artifact ID Field** (required on all artifacts):
- All artifacts now require a unique `id` field (UUID format)
- Applies to both top-level artifacts and test-specific artifacts

**Test Artifact References** (optional on tests):
- Tests can reference artifacts via the `artifact_ids` array
- Contains UUIDs matching artifact `id` fields

**Example**:

```json
{
  "artifacts": [
    {
      "id": "550e8400-e29b-41d4-a716-446655440000",
      "name": "training.log",
      "location": "/logs/training.log",
      "type": "log"
    }
  ],
  "results": {
    "tests": [
      {
        "test_name": "Training Steps 1-100",
        "status": "PASS",
        "artifact_ids": ["550e8400-e29b-41d4-a716-446655440000"]
      }
    ]
  }
}
```

**Benefits**:
- Clear relationship between tests and their outputs
- Easy identification of relevant artifacts when debugging failures
- Support for tests that produce multiple artifacts
- Traceable artifact provenance

#### Result Summary (Required)

Fast-path data for orchestration decisions:

- `overall_status`: PASS/FAIL/ERROR/TIMEOUT/SKIPPED/ABORTED
- `should_retry`: Boolean retry guidance
- `hosts_passed`: Count of passed hosts
- `hosts_failed`: Count of failed hosts
- `hosts_excluded`: Count of excluded hosts
- `bad_nodes`: Array of failed hostnames (optional)

#### Self-Describing Metrics

Every metric includes:

- `name`: Metric identifier
- `value`: Measured value
- `unit`: Unit of measurement (GB/s, ms, TFLOPS, etc.)
- `pass_criteria`: Expected value, tolerance, min/max (optional)
- `actual_vs_expected`: Comparison result (optional)

**Benefit**: No external knowledge needed to interpret metrics

#### Raw Output Preservation

Diagnostic data in `raw_output`:

- Healthcheck: All 75 individual check results (critical for RMA)
- NVSSVT: Full test execution logs and outputs
- Test execution: Command, stdout, stderr details
- **Dual purpose**: Structured data for operations, full data for analysis

#### Runtime Metadata

Test framework information for reproducibility:

- Framework name and version
- Platform and hardware details
- Execution environment
- **Generic structure**: Works for any test framework

#### Per-Host Results for Multi-Node Tests

MNST tests include `per_host_results`:

- Clear host or host-pair associations
- Metrics specific to each pairing
- Status per pairing

### Schema Improvements

#### DRY Principles

Test definition appears once (not duplicated in each result):

- Container image
- Command
- Version
- Parameters

**Benefit**: Smaller files, easier maintenance

#### Hierarchical Tests

Support for nested test structures:

- `subtests`: Nested test results
- Unlimited nesting depth
- Preserves test suite hierarchy

#### Flexible Platform Field

```json
// Simple
"platform": "AWS"

// Detailed (if needed)
"platform": {
  "provider": "AWS",
  "region": "us-west-2"
}
```

### Dual-Purpose Design

**For Orchestration & Reporting**:

- Structured fields extracted to database
- Fast queries on status, metrics, hosts
- `result_summary` for sub-second decisions
- Normalized data structure

**For Detailed Analysis**:

- Complete data in `raw_output`
- Full diagnostic details preserved
- Retrieved from object store as needed
- Deep-dive analysis without re-running tests

**Key Principle**: Object storage is cheap - preserve all useful data in raw_output while maintaining clean structured fields for orchestration.

### Migration from 1.0.1

#### What's Preserved

- ✅ All tests (100%)
- ✅ All metrics (100%)
- ✅ Test status and timing
- ✅ Host information
- ✅ Diagnostic details (in raw_output)

#### What's Restructured

- Artifact paths → test_name (cleaner)
- Duplicate metadata → DRY (single test_definition)
- Flat metrics → self-describing (with units)
- Extended_results → organized (raw_output per test)


All examples regenerated using validated 1.0.1 production data:

- **SNST**: 6,300+ lines with healthcheck details (75 checks), NVSSVT outputs, runtime metadata
- **MNST**: 600-8,900 lines with per-host results (30-612 entries) and clear node associations
- **Validation**: All 10 tests pass

### Backwards Compatibility

- 1.0.1 parsers will not work with 2.0.0 data (breaking changes)
- Use conversion tool to migrate existing data

---

**Version**: 2.0.0
**Released**: Not yet deployed
**Status**: In Review
**Last Updated**: November 13, 2025
