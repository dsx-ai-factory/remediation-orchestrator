# Screen Test Results Schema 2.1.0 - Field Reference

## Overview

The Screen Test Results Schema 2.1.0 is a self-describing format for GPU cluster validation test results. Tests produce complete, structured output that can be consumed by any system without test-specific parsing logic.

## Table of Contents

- [Schema ID](#schema-id)
- [Root Object](#root-object)
- [Orchestration](#orchestration)
- [Job](#job)
- [Result Summary](#result-summary)
- [Test Definition](#test-definition)
- [Execution Summary](#execution-summary)
- [Environment](#environment)
- [Results](#results)
- [Metrics](#metrics)
- [Errors](#errors)
- [Raw Output](#raw-output)

---

## Schema ID

**Schema ID**: `https://nvidia.com/schemas/screen-test-results/2.1.0`

The schema uses HTTPS URLs as logical identifiers (namespaces). These URLs:

- Serve as unique, version-specific identifiers
- Are not currently resolvable (no hosting yet)
- May be hosted in the future without schema changes

**Validation**: Our tools load schemas from local files. The validation process:

1. Loads main schema and definition files from local file system
2. Builds in-memory schema graph
3. Maps logical identifiers to loaded definitions
4. Validates data

---

## Root Object

### Required Fields

#### `schema_version`

- **Type**: string
- **Value**: `"2.1.0"`
- **Description**: Version of this schema format

#### `test_id`

- **Type**: string (UUID format)
- **Description**: Unique identifier for this test execution
- **Example**: `"550e8400-e29b-41d4-a716-446655440001"`

#### `test_type`

- **Type**: enum string
- **Values**: `"SNST"`, `"MNST"`, `"MRST"`, `"WLST"`
- **Description**: Type of screen test (enum ensures consistency)

#### `result_summary`

- **Type**: object
- **Description**: High-level summary for fast orchestration decisions
- **See**: [Result Summary](#result-summary)

#### `timestamp`

- **Type**: string (ISO 8601 date-time)
- **Description**: When the test was initiated
- **Example**: `"2025-01-15T14:30:00Z"`

#### `execution_summary`

- **Type**: object
- **Description**: Summary of test execution
- **See**: [Execution Summary](#execution-summary)

#### `environment`

- **Type**: object
- **Description**: System and hardware information
- **See**: [Environment](#environment)

#### `results`

- **Type**: object
- **Description**: Detailed test results
- **See**: [Results](#results)

### Optional Fields

#### `cluster_id`

- **Type**: string
- **Description**: Deprecated cluster identifier, retained for producers that still emit it. Required in 2.0.0, optional since 2.1.0.
- **Examples**: `"cloud-east-cs-001-v1"`, `"cloud-west-cs-002-v3"`, `"cloud-central-prod-01"`

#### `producer`

- **Type**: object
- **Description**: Tool that produced this results document, for provenance and debugging payload differences. New in 2.1.0.
- **Properties**: `name` (string, required), `version` (string, required)
- **Example**: `{"name": "veracity", "version": "0.2.0"}`

#### `test_definition`

- **Type**: object
- **Description**: Reference to test definition. Optional until test registry is available.
- **See**: [Test Definition](#test-definition)

#### `orchestration`

- **Type**: object
- **Description**: Orchestration context linking test execution to workflow and job systems. Can be populated at root level, test level, or both.
- **See**: [Orchestration](#orchestration)

#### `duration_seconds`

- **Type**: number
- **Description**: Total test execution duration in seconds
- **Minimum**: 0

#### `end_time`

- **Type**: string (ISO 8601)
- **Description**: When the test completed

#### `artifacts`

- **Type**: array
- **Description**: Test execution artifacts
- **Item Properties**:
  - `id` (string, required): Unique identifier (UUID format)
  - `name` (string, required): Artifact name
  - `location` (string, required): URI or path
  - `type` (string): Artifact type (log, test_output, metrics_file, trace, profile, etc.)
- **Example**:
  ```json
  {
    "id": "550e8400-e29b-41d4-a716-446655440000",
    "name": "training.log",
    "location": "/workspace/logs/training.log",
    "type": "log"
  }
  ```

#### `extensions`

- **Type**: object
- **Description**: Extension point for custom fields

---

## Result Summary

Fast-path summary for orchestration decisions.

### Required Fields

#### `overall_status`

- **Type**: enum string
- **Values**: `"PASS"`, `"FAIL"`, `"ERROR"`, `"TIMEOUT"`, `"SKIPPED"`, `"ABORTED"`
- **Description**: Overall test execution status

#### `should_retry`

- **Type**: boolean
- **Description**: Whether the orchestrator should retry this test

#### `hosts_passed`

- **Type**: integer
- **Minimum**: 0
- **Description**: Number of hosts that passed all tests

#### `hosts_failed`

- **Type**: integer
- **Minimum**: 0
- **Description**: Number of hosts that failed any test

#### `hosts_excluded`

- **Type**: integer
- **Minimum**: 0
- **Description**: Number of hosts excluded during execution

### Optional Fields

#### `bad_nodes`

- **Type**: array of strings
- **Description**: List of hostnames that failed (for fast RMA lookup)
- **Example**: `["node-003", "node-007", "node-012"]`

---

## Orchestration

Orchestration context linking test execution to workflow and job systems. Can be populated at root level, test level, or both for flexible reporting and correlation.

### Optional Fields

#### `workflow_id`

- **Type**: string
- **Description**: Temporal workflow ID
- **Examples**: `"bma_snst_abc123"`, `"screentest-validation-xyz"`

#### `run_id`

- **Type**: string
- **Description**: Temporal run ID
- **Examples**: `"temporal-run-456"`, `"019737d6-f565-7d52-9d2b-a47004835be1"`

#### `jobs`

- **Type**: array
- **Description**: Slurm jobs associated with this execution
- **Items**: [Job](#job) objects
- **Example**:
  ```json
  {
    "workflow_id": "screentest-validation-xyz",
    "run_id": "019737d6-f565-7d52-9d2b-a47004835be1",
    "jobs": [
      {"id": 9316082944, "status": "COMPLETED"},
      {"id": 9316082945, "status": "COMPLETED", "nodes": ["node-001", "node-002"]}
    ]
  }
  ```

### Usage Patterns

**Pattern 1: Root-level only** - All job information at root orchestration. Use when orchestration spawns a single job for the entire test.

**Pattern 2: Test-level only** - Each test carries its own orchestration. Use when tests spawn their own Slurm jobs (common for MRST/WLST).

**Pattern 3: Mixed** - Root for workflow overview, test-level for job correlation. Use when you need both workflow traceability and per-test job tracking.

```json
{
  "orchestration": {
    "workflow_id": "maestro_workflow_abc123",
    "run_id": "temporal_run_xyz789"
  },
  "results": {
    "tests": [
      {
        "test_name": "Qualification Phase",
        "status": "PASS",
        "orchestration": {
          "jobs": [{ "id": 8501234567, "status": "COMPLETED" }]
        }
      },
      {
        "test_name": "Production Bandwidth Test",
        "status": "PASS",
        "orchestration": {
          "jobs": [{ "id": 8501234568, "status": "COMPLETED" }]
        }
      }
    ]
  }
}
```

---

## Job

Slurm job with required ID and optional metadata for correlation and reporting.

### Required Fields

#### `id`

- **Type**: integer
- **Description**: Slurm job ID
- **Examples**: `9316082944`, `12345678`, `42`

### Optional Fields

#### `status`

- **Type**: enum string
- **Values**: `"PENDING"`, `"RUNNING"`, `"COMPLETED"`, `"FAILED"`, `"CANCELLED"`, `"TIMEOUT"`
- **Description**: Job completion status from Slurm

#### `start_time`

- **Type**: string (ISO 8601)
- **Description**: Job start time

#### `end_time`

- **Type**: string (ISO 8601)
- **Description**: Job end time

#### `nodes`

- **Type**: array of strings
- **Description**: Nodes allocated to this job
- **Example**: `["node-001", "node-002"]`

#### `exit_code`

- **Type**: integer
- **Description**: Job exit code

---

## Test Definition

Reference to test definition and execution parameters.

### Required Fields

#### `uri`

- **Type**: string (URI format)
- **Description**: Location of test definition
- **Examples**:
  - `"https://maestro.example.com/tests/snst/nccl/v1.2.0"`
  - `"maestro://tests/dcgm/diagnostics/v2.1.0"`

#### `version`

- **Type**: string
- **Pattern**: `^v?\d+\.\d+\.\d+(-[a-zA-Z0-9]+)?$`
- **Description**: Version of test definition
- **Examples**: `"1.0.0"`, `"v2.1.3"`

### Optional Fields

#### `name`

- **Type**: string
- **Description**: Name from test definition

#### `description`

- **Type**: string
- **Description**: What the test validates

#### `container_uri`

- **Type**: string
- **Description**: Container image URI
- **Examples**: `"nvcr.io/nvidia/pytorch:25.06-py3"`

#### `command`

- **Type**: string
- **Description**: Command to execute
- **Examples**: `"python /tests/nccl_bandwidth.py"`

#### `parameters`

- **Type**: object
- **Description**: Parameters passed to test
- **Example**: `{"message_size": "1GB", "iterations": 100}`

---

## Execution Summary

Summary of how the test actually executed.

**Terminology**: This section uses "iterations" for workload iterations (e.g., MRST/WLST running 170k+ iterations) and "attempts" for test retries.

### Required Fields

#### `hosts_targeted`

- **Type**: integer
- **Minimum**: 1
- **Description**: Number of hosts originally targeted

#### `hosts_tested`

- **Type**: integer
- **Minimum**: 0
- **Description**: Number of hosts that actually ran tests

### Optional Fields

#### `iterations_completed`

- **Type**: integer
- **Description**: Number of workload iterations completed

#### `iterations_planned`

- **Type**: integer
- **Description**: Number of workload iterations originally planned

#### `iteration_summary`

- **Type**: object
- **Description**: Statistical summary for iterative workloads
- **Properties**:
  - `passed_iterations` (integer, required): Workload iterations that passed
  - `failed_iterations` (integer, required): Workload iterations that failed
  - `hosts_excluded_by_iteration` (object): Map of workload iteration number to hostnames excluded at that iteration

#### `iteration_results`

- **Type**: oneOf (array or object)
- **Optional**: Yes - only include when detailed per-iteration tracking is needed
- **Description**: Per-iteration workload results
- **For <100 iterations**: Inline array of iteration objects with iteration number, status, timestamp, duration, key metrics, and message
- **For >=100 iterations**: Reference to external file with artifact_location, format, compression, and checksum
- **Note**: Most tests only need `iteration_summary` for aggregated statistics

#### `total_attempts`

- **Type**: integer
- **Default**: 1
- **Description**: Total number of test attempts (1 = initial run, 2+ includes retries)

#### `attempts`

- **Type**: array
- **Description**: Detailed information about each test attempt (initial + any retries)
- **Item Properties**:
  - `attempt_number` (integer, required): 1 = initial, 2 = first retry, etc.
  - `timestamp` (string, required): When attempt was initiated
  - `overall_status` (enum, required): PASS, FAIL, ERROR, TIMEOUT, SKIPPED, ABORTED
  - `duration_seconds` (number): Duration of this attempt
  - `iterations_completed` (integer): Workload iterations completed in this attempt
  - `hosts_tested` (integer): Hosts tested in this attempt
  - `hosts_passed` (integer): Hosts that passed in this attempt
  - `hosts_failed` (integer): Hosts that failed in this attempt
  - `hosts_unknown` (integer): Hosts with unknown status
  - `hosts_excluded` (array): Hosts excluded during this attempt, each with:
    - `hostname` (string, required)
    - `reason` (string, required): e.g., "Insufficient nodes per rack", "Host in maintenance mode"
    - `timestamp` (string): When excluded
    - `iteration` (integer): Workload iteration when exclusion occurred
  - `reason` (string): Reason for retry (for attempt_number > 1)
  - `message` (string): Additional details about this attempt
  - `jobs` (array): Slurm jobs associated with this attempt (see [Job](#job))

---

## Environment

Essential environment identifiers for asset management correlation.

### Required Fields

#### `hosts`

- **Type**: array (minItems: 1)
- **Description**: Information about each host
- **Each host requires**:
  - `hostname` (string, required): Host identifier

### Optional Fields

#### `cluster`

- **Type**: object
- **Description**: Cluster-level environment information
- **Properties**:
  - `platform` (enum string): Platform where cluster is deployed. Valid values: BARE_METAL, AWS, GCP, AZURE, OCI, OTHER
  - `region` (string): Cloud region or datacenter location (e.g., "us-west-2", "datacenter-01")

### Optional Host Fields

#### `resource_id`

- **Type**: string
- **Description**: Cloud/platform resource ID for this host
- **Examples**: `"i-1234567890abcdef0"`, `"ocid1.instance.oc1..."`

#### `hardware_identifiers`

- **Type**: array
- **Description**: Hardware serial numbers for this host
- **Item Properties**:
  - `type` (string, required): Identifier type (system_serial, gpu_serial, network_interface_mac, etc.)
  - `value` (string, required): The identifier value
  - `description` (string): Optional context

---

## Results

Test results organized hierarchically.

### Required Fields

#### `tests`

- **Type**: array
- **Description**: Hierarchical test results
- **Each test requires**:
  - `test_name` (string, required)
  - `status` (enum, required): PASS, FAIL, ERROR, TIMEOUT, SKIPPED, ABORTED

### Optional Fields

#### `status_message`

- **Type**: string
- **Description**: Descriptive message about test outcome

#### `host_results`

- **Type**: array
- **Description**: Per-host result breakdown
- **Item Properties**:
  - `hostname` (string, required)
  - `status` (enum, required)
  - `message` (string): Host-specific message
  - `failed_at` (object): When/where host failed

### Test Result Object

Each test in the `tests` array:

#### Required Fields

- `test_name` (string): Name of test
- `status` (enum): PASS, FAIL, ERROR, TIMEOUT, SKIPPED, ABORTED

#### Optional Fields

- `test_type` (string): test, suite, subtest, benchmark, diagnostic
- `start_time` (string): ISO 8601 timestamp
- `end_time` (string): ISO 8601 timestamp
- `duration_seconds` (number): Test duration
- `message` (string): Test message
- `tags` (array): Categorization tags
- `error` (object): Error details if failed
- `metrics` (array): Test metrics
- `raw_output` (object): Complete test output
- `subtests` (array): Nested subtests
- `per_host_results` (array): Per-host breakdown for this test
- `artifact_ids` (array of strings): List of artifact IDs (UUIDs) produced by this test
- `artifacts` (array): Test-specific artifacts (each requires `id`, `name`, `type`)
- `orchestration` (object): Per-test orchestration context with jobs array (see [Orchestration](#orchestration))
- `extensions` (object): Custom fields

##### Artifact Correlation

Tests can reference artifacts they produce using the `artifact_ids` field:

```json
{
  "test_name": "GPU Profiling",
  "status": "PASS",
  "artifact_ids": [
    "550e8400-e29b-41d4-a716-446655440000",
    "6ba7b810-9dad-11d1-80b4-00c04fd430c8"
  ]
}
```

These IDs correspond to artifacts defined either at the top level or within the test itself. This enables consumers to:
- Identify which artifacts to examine when a test fails
- Trace artifact provenance back to the producing test
- Efficiently retrieve relevant diagnostic data

---

## Metrics

Self-describing performance or functional metrics.

### Required Fields

#### `name`

- **Type**: string
- **Description**: Metric identifier
- **Examples**: `"bandwidth"`, `"latency"`, `"throughput"`

#### `value`

- **Type**: number, boolean, or string
- **Description**: Measured value

#### `unit`

- **Type**: string
- **Description**: Unit of measurement
- **Examples**: `"GB/s"`, `"ms"`, `"TFLOPS"`, `"°C"`, `"%"`

### Optional Fields

#### `pass_criteria`

- **Type**: object
- **Description**: Runtime-configured pass/fail criteria
- **Properties**:
  - `expected` (number): Expected value
  - `tolerance` (number): Acceptable tolerance
  - `tolerance_type` (string): "percentage" or "absolute"
  - `min` (number): Minimum acceptable
  - `max` (number): Maximum acceptable

#### `actual_vs_expected`

- **Type**: number
- **Description**: Comparison result if criteria provided
- **Example**: `1.5` (1.5% above expected)

#### `extensions`

- **Type**: object
- **Description**: Additional metric context

---

## Errors

Execution error that prevented test completion.

### Required Fields

#### `category`

- **Type**: enum string
- **Values**: `"setup_error"`, `"execution_error"`, `"infrastructure_error"`, `"timeout_error"`, `"configuration_error"`, `"resource_error"`, `"network_error"`, `"permission_error"`, `"unknown_error"`, `"other_error"`
- **Description**: Error category

#### `message`

- **Type**: string
- **Description**: Human-readable error message

### Optional Fields

#### `subcategory`

- **Type**: string
- **Description**: More specific error classification
- **Examples**: `"threshold_not_met"`, `"gpu_not_found"`, `"connection_refused"`

#### `severity`

- **Type**: enum string
- **Values**: `"debug"`, `"info"`, `"warning"`, `"error"`, `"critical"`
- **Default**: `"error"`

#### `details`

- **Type**: string
- **Description**: Additional technical details

#### `code`

- **Type**: string
- **Description**: Error code if applicable

#### `exit_code`

- **Type**: integer
- **Description**: Process exit code

#### `retryable`

- **Type**: boolean
- **Default**: false
- **Description**: Whether error is potentially retryable

#### `remediation`

- **Type**: string
- **Description**: Suggested remediation steps
- **Example**: `"Check InfiniBand fabric health; See MOP-12345"`

#### `timestamp`

- **Type**: string (ISO 8601)
- **Description**: When error occurred

#### `context`

- **Type**: object
- **Description**: Additional error context

---

## Raw Output

Test output captured using one of three strategies.

### Strategy 1: Separate stdout/stderr

**Required**: `stdout`
**Optional**: `stderr`, `exit_code`, `signal`, `command`, `arguments`, `working_directory`, `environment`, `logs`

### Strategy 2: Combined output

**Required**: `combined`
**Optional**: `exit_code`, `signal`, `command`, `arguments`, `working_directory`, `environment`, `logs`

### Strategy 3: Structured output

**Required**: `structured_output`
**Optional**: `stderr`, `exit_code`, `signal`, `command`, `arguments`, `working_directory`, `environment`, `logs`

### Common Optional Fields

#### `exit_code`

- **Type**: integer
- **Description**: Process exit code

#### `command`

- **Type**: string
- **Description**: Exact command executed

#### `arguments`

- **Type**: array of strings
- **Description**: Command arguments

#### `working_directory`

- **Type**: string
- **Description**: Execution directory

#### `environment`

- **Type**: object
- **Description**: Environment variables
- **AdditionalProperties**: string values

#### `logs`

- **Type**: array
- **Description**: Additional log files
- **Item Properties**:
  - `name` (string, required): Log identifier
  - `path` (string): Original path
  - `content` (string): Inline content (small logs)
  - `location` (string): External location (large logs)
  - `size_bytes` (integer): Log size
  - `encoding` (string): Encoding (utf-8, base64, etc.)

---

## Validation

Validate screen_test_results.json files from the Remediation Orchestrator root (`remediation-orchestrator/` in the monorepo):

```bash
bazel test //validation/schemas/2.1.0:validate_examples
```

---

## See Also

- [Schema overview](../README.md) - Schema versions and validation commands
- [examples/](examples/) - Example test results
