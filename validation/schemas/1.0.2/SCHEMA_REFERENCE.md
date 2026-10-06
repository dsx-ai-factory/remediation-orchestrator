# Screen Test Results Schema 1.0.2 - Field Reference

## Overview

The Screen Test Results Schema 1.0.2 represents the current production format for test results aggregated by Remediation Orchestrator. This format combines wfrun execution metadata with test-specific outputs into a single combined_results.json file.

The schema defined here as version 1.0.2 was created to reflect the JSON payloads already being used in production.
While this schema should be sufficient to validate 1.0.2 results, it is not currently used in the production of those results.

## Top-Level Fields

### Required Fields

#### `id`

- **Type**: string (UUID format)
- **Description**: Remediation Orchestrator run ID (UUID)
- **SNST**: Remediation Orchestrator run ID for single node test execution
- **MNST**: Remediation Orchestrator run ID for multi-node test execution
- **Example**: `"019a2688-a893-7640-89e5-2dceae4f2ab6"`

#### `date_time`

- **Type**: integer
- **Description**: Unix timestamp of test execution
- **Example**: `1748988622` (June 3, 2025 15:10:22 GMT)

#### `name`

- **Type**: string
- **Description**: Test target identifier UUID
- **Example**: `019a2688-a893-7640-89e5-2dceae4f2ab6`
- **Note**: In 1.0.0 this was a nautobot id

#### `passed`

- **Type**: boolean
- **Description**: Overall pass/fail status
- **True**: All tests passed
- **False**: At least one test failed

#### `workflow`

- **Type**: string (URL)
- **Description**: Temporal workflow URL
- **Example**: `"https://maestro.example.com/temporal/namespaces/default/workflows/..."`

### Optional Fields

#### `schema_version`

- **Type**: string
- **Description**: Schema version identifier
- **Note**: If empty or missing, defaults to "1.0.0"
- **Example**: `"1.0.2"`

#### `members`

- **Type**: array of strings
- **Description**: Hostnames of tested nodes
- **SNST**: hostname in `name` field
- **MNST**: 16-18 hostnames typically
- **Example**: `["pool1-0361.oci-hsg-cs-001", "pool1-0362.oci-hsg-cs-001"]`
- **Note**: This is duplicated in member_names for legacy reasons.

#### `member_names`

- **Type**: array of strings
- **Description**: Hostnames of tested nodes
- **SNST**: Empty array (hostname in `name` field)
- **MNST**: 16-18 hostnames typically
- **Example**: `["pool1-0361.oci-hsg-cs-001", "pool1-0362.oci-hsg-cs-001"]`

#### `failed_members`

- **Type**: array of strings
- **Description**: Hostnames of nodes that failed tests
- **SNST**: expected to be empty
- **MNST**: hostnames of failing hosts
- **Example**: `["pool1-0999.oci-hsg-cs-001", "pool1-0999.oci-hsg-cs-018"]`

#### `results_file`

- **Type**: string or null
- **Description**: Path to results file
- **Production**: Almost always null

#### `messages`

- **Type**: array of strings or null
- **Description**: Additional messages from test execution
- **Production**: Often null, populated on failures

#### `results`

- **Type**: object
- **Description**: Object with artifact paths as keys, result entries as values
- **Structure**: `{"artifacts/runs/.../results.json": {result_entry}}`
- **See**: [Result Entry Structure](#result-entry-structure)

#### `extended_results`

- **Type**: object
- **Description**: Object with artifact paths as keys, test-specific outputs as values
- **Structure**: Varies by test type
- **See**: [Extended Results Patterns](#extended-results-patterns)

---

## Result Entry Structure

Each entry in the `results` object contains execution metadata from wfrun:

### Required Fields

#### `result`

- **Type**: string
- **Values**: `"PASS"`, `"FAIL"`
- **Description**: Test execution status

#### `category`

- **Type**: string
- **Description**: Test category
- **Common Values**: `"HEALTH"`, `"EUD"`, `"SCREEN_TEST"`

#### `message`

- **Type**: string
- **Description**: Human-readable result message
- **Examples**: `"Healthcheck Passed"`, `"NVSSVT PASS, Test: [L0] Profile: [gb200]"`

### Optional Fields

#### `shoreline`

- **Type**: object
- **Description**: Shoreline execution context
- **Properties**:
  - `node_id` (string): Node identifier
  - `cluster_name` (string): Cluster name (often empty)
  - `notebook_id` (string): Notebook identifier
  - `notebook_run_id` (string): Notebook run identifier

#### `wfrun`

- **Type**: object
- **Description**: Workflow run execution details
- **See**: [Wfrun Structure](#wfrun-structure)

#### `raw_result`

- **Type**: object
- **Description**: Raw result from test
- **Properties**: Usually mirrors top-level result, category, message with additional schema field

---

## Wfrun Structure

Execution metadata from wfrun:

### Required Fields

#### `name`

- **Type**: string
- **Description**: Test name
- **Examples**: `"healthcheck"`, `"nvssvt"`, `"dcgm_diag"`, `"nccl"`, `"multinode_network_ns"`

#### `image`

- **Type**: string
- **Description**: Container image used for execution
- **Examples**: `"docker://nvcr.io/0535090098804401/prd/health-prd:v4.3.0"`

#### `command`

- **Type**: string
- **Description**: Command executed in container
- **Examples**: `"/opt/bin/wrappers/healthcheck --from-host"`

#### `version`

- **Type**: string
- **Description**: wfrun version
- **Examples**: `"v3.4.1"`, `"v2.5.0"`

#### `start`

- **Type**: string (ISO 8601)
- **Description**: Test start time
- **Example**: `"2025-06-03T15:10:22-07:00"`

#### `end`

- **Type**: string (ISO 8601)
- **Description**: Test end time
- **Example**: `"2025-06-03T15:10:27-07:00"`

#### `timings`

- **Type**: array of timing objects
- **Description**: Internal wfrun execution timings
- **Structure**: `[{"name": "exec", "duration": "4.863316705s"}]`

### Optional Fields

#### `trace`

- **Type**: string
- **Description**: Trace identifier for debugging
- **Example**: `"e07ae3419443405b3dc4261628328297"`

---

## Extended Results Patterns

The `extended_results` object contains test-specific outputs. Structure varies by test type.

### SNST Patterns

#### Healthcheck Output

**Key**: `artifacts/runs/.../logs-healthcheck/wfrun-start.stdout.log`

**Structure**:

```json
{
  "hostname": "pool2-0060",
  "host_state": null,
  "cluster_name": "oci-syd-qs-001",
  "summary": "All checks passed (81/81)",
  "checks_count": 81,
  "fail_count": 0,
  "pass_count": 81,
  "action": null,
  "failed_checks": [],
  "failed_detail": [],
  "passed_checks": [...]
}
```

#### NVSSVT Results

**Key**: `artifacts/runs/.../logs-nvssvt/extended_results.json`

**Structure**:

```json
{
  "nvssvt_results": {
    "RuntimeDetails": {
      "NVSSVT": "1.3.2",
      "Target Server Platform": "arm64",
      "Target NVIDIA Baseboard": "GB200 NVL",
      "Total Execution Time": "0:00:37"
    },
    "TestSuites": [{
      "Management Suite": "Microbenchmarks",
      "Subcategory": "DGEMM",
      "Total": 1,
      "Pass": 1,
      "Fail": 0
    }]
  },
  "nvssvt_microbenchmark_results": {
    "ExecutionSummary": {...},
    "TestCaseBreakdown": [{
      "TestName": "DGEMM",
      "Result": 17.5,
      "Baseline": 16.0,
      "Margin": 5.0,
      "Comparison": 9.375,
      "Passed": true
    }]
  }
}
```

#### DCGM Diagnostics

**Key**: `artifacts/runs/.../logs-dcgm/dcgmi.json`

**Structure**:

```json
{
  "DCGM GPU Diagnostic": {
    "test_categories": [{
      "category": "Deployment",
      "tests": [{
        "name": "PCIe",
        "results": [{
          "gpu_ids": "0",
          "info": "GPU 0 to Host bandwidth: 55.24 GB/s",
          "status": "Pass"
        }]
      }]
    }]
  }
}
```

### MNST Patterns

#### iperf3 Network Tests

**Key**: `artifacts/runs/.../logs-multinode_network_ns/extended_results.json`

**Structure**:

```json
{
  "name": "Network | N/S | iperf3",
  "description": "IPERF3 network throughput test",
  "nodes": ["pool1-0361", "pool1-0362", ...],
  "command": [...],
  "passed": true,
  "test_suites": [{
    "nodes": ["pool1-0361", "pool1-0362"],
    "name": "--fq-rate=12.5G --parallel=16",
    "tests": [{
      "name": "rx_bits_per_second",
      "constraint": {
        "comparison": ">=",
        "value": 170000000000,
        "unit": "b/s"
      },
      "passed": true,
      "reason": "189416600306b/s >= 170000000000b/s"
    }],
    "values": {
      "rx_bits_per_second": 189416600306.22974,
      "tx_bits_per_second": 185620825604.61176
    }
  }]
}
```

#### multinccl Tests

**Key**: `artifacts/runs/.../logs-multinode_network_ew/extended_results.json`

**Structure**:

```json
{
  "name": "Network | E/W | multinccl",
  "nodes": ["*"],
  "test_suites": [{
    "name": "all_reduce_perf_mpi",
    "nodes": ["*"],
    "test_suites": [{
      "name": "1073741824",
      "nodes": ["*"],
      "values": {
        "oop_busbw": 850.5
      },
      "tests": [{
        "name": "oop_busbw",
        "constraint": {
          "comparison": ">=",
          "value": 725,
          "unit": "Gb/s"
        },
        "passed": true
      }]
    }]
  }]
}
```

---

## Common Patterns

### Test Categories

| Category | Description | Examples |
|----------|-------------|----------|
| `HEALTH` | Health check tests | Healthcheck |
| `EUD` | Extended Utility Diagnostics | DCGM diagnostics |
| `SCREEN_TEST` | Screen test benchmarks | NVSSVT, NCCL, Nemotron |

### Artifact Path Structure

Pattern: `artifacts/runs/<notebook_run_id>/logs-<test_type>/results.json`

Examples:

- `artifacts/runs/9316082944_0_1/logs-healthcheck/results.json`
- `artifacts/runs/9316094844_0_1/logs-nvssvt/results.json`
- `artifacts/runs/11787738321_0_1/logs-multinode_network_ns/results.json`

### Extended Results Keys

Common patterns:

- `extended_results.json` - Aggregated test outputs
- `wfrun-start.stdout.log` - Execution logs
- `NVSSVTSummaryReport.json` - NVSSVT summary
- `Node_service_status.json` - Service status
- Individual test outputs (e.g., `DGEMM_Out.json`, `summaryDGEMM.json`)

---

## Validation

Validate combined_results.json files:


```bash
bazel test //validation/schemas/1.0.2:validate_examples
```

---

## See Also

- [README.md](README.md) - Schema overview and usage guide
- [examples/](examples/) - Production data samples
