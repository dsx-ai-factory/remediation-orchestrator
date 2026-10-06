# Screen Test Results Schema Version 1.0.2

## Overview

The Screen Test Results Schema Version 1.0.2 is the current production format for GPU cluster validation test results. This format is produced by Remediation Orchestrator, which aggregates wfrun execution metadata with test-specific outputs.
The schema defined here as version 1.0.2 was created to reflect the JSON payloads already being used in production.
While this schema should be sufficient to validate 1.0.2 results, it is not currently used in the production of those results.

## Changes from 1.0.1

- Added `failed_members` field: Optional array of strings containing hostnames of nodes that failed tests

**Production Status**: Currently in use
**Format**: combined_results.json
**Producers**: Remediation Orchestrator
**Consumers**: Spyglass, Superset, Remediation Orchestrator

## Schema File

**File**: `screen_test_results_schema.json`
**Format**: JSON Schema Draft 7

## File Structure

```
1.0.2/
├── screen_test_results_schema.json  # Main schema
├── SCHEMA_REFERENCE.md              # Field-by-field documentation
├── BUILD.bazel                      # Bazel validation tests
├── README.md                        # This file
└── examples/                        # Production samples
    ├── snst_passed.json             # SNST passed
    ├── snst_failed.json             # SNST failed
    ├── mnst_passed.json             # MNST passed
    └── mnst_failed.json             # MNST failed
```

## Key Characteristics

- **Artifact-path based**: Results organized by file paths
- **Aggregated by Remediation Orchestrator**: Combines workflow execution metadata with test outputs
- **Freeform extended_results**: Test-specific output data structure varies by test
- **Typical Sizes**: 240 KB - 1.4 MB depending on test type and number of hosts

## Examples

The examples directory contains production data from real test runs:

- Single node and multi-node test examples
- Passed and failed scenarios
- Representative test output structures
- Realistic file sizes (up to 1.4 MB)


## Field Reference

Complete field documentation: [SCHEMA_REFERENCE.md](SCHEMA_REFERENCE.md)

### Quick Reference

**Top-Level Fields**:

- `id`: Remediation Orchestrator run ID (UUID)
- `name`: Test target identifier
- `date_time`: Unix timestamp
- `passed`: Overall pass/fail (boolean)
- `workflow`: Temporal workflow URL
- `members`, `member_names`: Host lists for multi-node tests
- `failed_members`: Hostnames of nodes that failed tests (optional)
- `results`: Test results by artifact path
- `extended_results`: Test-specific output data

**Result Entry Structure**:

- `result`: PASS/FAIL
- `category`: Test category
- `message`: Human-readable result
- `wfrun`: Workflow execution metadata
- `shoreline`: Remediation Orchestrator context
- `raw_result`: Raw test output

## Validation

```bash
# Validate all examples
bazel test //validation/schemas/1.0.2:validate_examples

# Validate specific file
bazel run //validation/schemas/tools/validate_schema -- \
  $(pwd)/validation/schemas/1.0.2/screen_test_results_schema.json \
  $(pwd)/path/to/combined_results.json
```

**Version**: 1.0.2
**Status**: Production (current)
**Last Updated**: January 29, 2026
