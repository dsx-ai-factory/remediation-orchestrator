# Screen Test Results Schema Version 1.0.2

## Overview

The Screen Test Results Schema Version 1.0.2 documents a supported legacy format for GPU cluster validation test results. This format is produced by Remediation Orchestrator, which aggregates wfrun execution metadata with test-specific outputs.
This reference describes the versioned payload contract; a deployment may validate
results when producing or consuming them. It does not imply that every producer
performs schema validation.

## Changes from 1.0.1

- Added `failed_members` field: Optional array of strings containing hostnames of nodes that failed tests

**Status**: Supported legacy format
**Format**: combined_results.json
**Producers**: Remediation Orchestrator
**Consumers**: JSON-compatible reporting and analysis systems, including Remediation Orchestrator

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
└── examples/                        # Reviewed example fixtures
    ├── snst_passed.json             # SNST passed
    ├── snst_failed.json             # SNST failed
    ├── mnst_passed.json             # MNST passed
    └── mnst_failed.json             # MNST failed
```

## Key Characteristics

- **Artifact-path based**: Results organized by file paths
- **Aggregated by Remediation Orchestrator**: Combines workflow execution metadata with test outputs
- **Freeform extended_results**: Test-specific output data structure varies by test

## Examples

The examples directory contains reviewed fixtures illustrating the format:

- Single node and multi-node test examples
- Passed and failed scenarios
- Representative test output structures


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

Run these commands from the Remediation Orchestrator repository root
(`remediation-orchestrator/` in the enclosing source checkout).

```bash
# Validate all examples
bazel test //validation/schemas/1.0.2:validate_examples

# Validate specific file
bazel run //validation/schemas/tools/validate_schema -- \
  $(pwd)/validation/schemas/1.0.2/screen_test_results_schema.json \
  $(pwd)/path/to/combined_results.json
```

**Version**: 1.0.2
**Status**: Supported legacy format
**Last Updated**: January 29, 2026
