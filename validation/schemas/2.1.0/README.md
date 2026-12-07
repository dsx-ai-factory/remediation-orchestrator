# Screen Test Results Schema Version 2.1.0

## Overview

The Screen Test Results Schema Version 2.1.0 is a self-describing format for GPU cluster validation test results. Tests produce complete, structured output that includes all context needed for reporting without test-specific parsers.

## Changes from 2.0.0

- `cluster_id` is no longer required. The field remains defined so producers that still emit it validate cleanly, but it is deprecated: tenant scoping supersedes it and new producers should omit it.
- New optional top-level `producer` object (`{"name": ..., "version": ...}`) identifying the tool that generated the document.

Everything else is identical to 2.0.0. See [CHANGELOG_2.1.0.md](../documentation/CHANGELOG_2.1.0.md).

**Status**: Supported format
**Format**: screen_test_results.json
**Producer**: Test itself (no aggregation layer needed)
**Consumers**: Any system with JSON Schema support

## Schema File

**File**: `screen_test_results_schema.json`
**Format**: JSON Schema Draft 7
**Modular**: 9 definition files + 1 vocabulary file

## File Structure

```
2.1.0/
├── screen_test_results_schema.json  # Main schema
├── SCHEMA_REFERENCE.md              # Field-by-field documentation
├── BUILD.bazel                      # Bazel validation tests
├── README.md                        # This file
├── definitions/                     # Schema modules
│   ├── environment.json             # Host/platform info
│   ├── error.json                   # Error structure
│   ├── execution_summary.json       # Execution tracking
│   ├── job.json                     # Slurm job with metadata
│   ├── metric.json                  # Performance metrics
│   ├── orchestration.json           # Workflow/job orchestration
│   ├── raw_output.json              # Test output
│   ├── results.json                 # Test results
│   └── test_definition.json         # Test definition
├── vocabularies/
│   └── units.json                   # Standard units
└── examples/                        # Example test results
    ├── snst/                        # Single node tests
    ├── mnst/                        # Multi-node tests
    ├── mrst/                        # Multi-rack tests
    └── wlst/                        # Workload tests
```

## Key Features

### Self-Describing
- **Units included**: Every metric has its unit ("GB/s", "ms", "TFLOPS")
- **Criteria included**: Pass/fail thresholds in results
- **Context complete**: No external knowledge needed

### Universal Structure
- **One parser**: Works for all test types
- **Standard metrics**: Same structure for all performance data
- **Hierarchical tests**: Unlimited nesting with subtests

### Multi-Host & Iteration Support
- **Explicit host tracking**: `host_results` array
- **Iteration support**: Support for tracking workload iterations (MRST/WLST)
- **Duration tracking**: Support for tracking total durations
- **Retry tracking**: Full attempt history with per-attempt results
- **Exclusion tracking**: Why and when hosts were excluded

### Fast Orchestration
- **result_summary**: Sub-millisecond status checks
- **bad_nodes**: Quick RMA lookup
- **should_retry**: Direct retry guidance

### Cluster-Aware
- **orchestration**: Temporal/Slurm traceability


See [Version 2.0 changes](../documentation/CHANGELOG_2.0.0.md) for details.

## Examples

The examples directory contains reviewed fixtures for these result scenarios:

**SNST (Single Node)**:

- `snst/single_node_pass.json` - 14 tests, 60 metrics, comprehensive raw_output with healthcheck details and NVSSVT full outputs
- `snst/single_node_fail.json` - 14 tests with diagnostic details

**MNST (Multi-Node)**:

- `mnst/multi_node_pass.json` - 16 hosts, multinccl, all passed
- `mnst/multi_node_network_failure.json` - 18 hosts, network test failures with detailed metrics

**MRST (Multi-Rack)**:

- `mrst/multi_rack_with_filtering.json` - Host filtering with exclusions (hypothetical)

**WLST (Workload)**:

- `wlst/workload_pass.json` and `wlst/workload_fail.json` - Passing and failing workload scenarios

## Field Reference

Complete field documentation: [SCHEMA_REFERENCE.md](SCHEMA_REFERENCE.md)

### Quick Reference

**Required Top-Level**:
- `schema_version`, `test_id`, `test_type`
- `result_summary` (overall_status, should_retry, host counts)
- `timestamp`, `execution_summary`
- `environment`, `results`

**Optional Top-Level**:
- `producer` (name, version)
- `test_definition`
- `orchestration` (workflow_id, run_id, job_id)
- `duration_seconds`, `end_time`
- `artifacts`, `extensions`

**Orchestration** (can appear at root, test, or both levels):
- `workflow_id`: Temporal workflow ID
- `run_id`: Temporal run ID
- `jobs`: Array of job objects with required `id` and optional metadata (status, times, nodes)

## Validation

Run these commands from the Remediation Orchestrator repository root
(`remediation-orchestrator/` in the enclosing source checkout).

### With Bazel (Recommended)
```bash
# Validate all examples
bazel test //validation/schemas/2.1.0:validate_examples

# Validate all schemas
bazel test //validation/schemas:validate_all_schemas

# Validate specific file
bazel run //validation/schemas/tools/validate_schema -- \
  $(pwd)/validation/schemas/2.1.0/screen_test_results_schema.json \
  $(pwd)/path/to/test_result.json
```


## Integration

### For Test Implementations
```python
# Tests write 2.1.0 directly
result = {
    "schema_version": "2.1.0",
    "test_id": str(uuid.uuid4()),
    "test_type": "SNST",
    "result_summary": {
        "overall_status": "PASS",
        "should_retry": False,
        "hosts_passed": 1,
        "hosts_failed": 0,
        "hosts_excluded": 0
    },
    # ... rest of structure
}

# Validate before writing
validate_against_schema(result)
```

<a id="for-maestroorchestrators"></a>

### For Remediation Orchestrator / other orchestrators
```python
# Add orchestration context after test completes
result['orchestration'] = {
    'workflow_id': workflow_id,
    'run_id': run_id,
    'jobs': [
        {'id': int(slurm_job_id), 'status': 'COMPLETED'},
        # Additional jobs if test spawned multiple
    ]
}

# Or add orchestration at test level for correlation
for test in result['results']['tests']:
    test['orchestration'] = {
        'jobs': [{'id': int(test_specific_job_id)}]
    }

# For failures, populate bad_nodes
if result['result_summary']['overall_status'] == 'FAIL':
    bad_nodes = [h['hostname'] for h in result['results']['host_results']
                 if h['status'] in ['FAIL', 'ERROR']]
    if bad_nodes:
        result['result_summary']['bad_nodes'] = bad_nodes
```

### For Consumers
```python
# Universal parser works for all test types
from jsonschema import validate

# Validate
validate(instance=result, schema=schema)

# Extract metrics (same code for all tests)
for test in result['results']['tests']:
    for metric in test.get('metrics', []):
        print(f"{metric['name']}: {metric['value']} {metric['unit']}")
```

## JSON Schema Language Support

This schema works with any JSON Schema validator:
- **Python**: `jsonschema` library
- **Go**: `github.com/santhosh-tekuri/jsonschema/v6`
- **JavaScript**: `ajv`
- **Java**: `everit-org/json-schema`

The schema IS the validation - no custom code needed.

---

**Version**: 2.1.0
**Last Updated**: July 21, 2026

