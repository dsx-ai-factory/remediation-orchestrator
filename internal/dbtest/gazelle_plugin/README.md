<a id="gazelle-plugin-maestro-dbtest-cpu-tagging"></a>

# Gazelle Plugin: Remediation Orchestrator dbtest CPU Tagging

This Gazelle plugin automatically adds `cpu:2` tags to `go_test` targets that import the `github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest` package, ensuring proper resource allocation for tests using embedded PostgreSQL.

## Background

### The Problem

When running tests that use embedded PostgreSQL through the `dbtest` package, the test process spawns multiple PostgreSQL background processes:
- checkpointer
- background writer  
- walwriter
- logical replication launcher
- client backends

However, Bazel's local resource scheduler only tracks the parent test process by default. Without explicit CPU reservation, these additional processes can lead to CPU oversubscription when multiple tests run in parallel, causing:
- Test flakiness due to resource contention
- Slower test execution
- System instability on CI machines

### The Solution

According to the [Bazel Test Encyclopedia](https://bazel.build/reference/test-encyclopedia#other-resources), tests can use tags like `cpu:n` to reserve `n` CPU cores. This ensures Bazel's scheduler accounts for the actual resource usage.

Based on our analysis using `embedded_pg_process_test`, we found that embedded PostgreSQL typically spawns 6 processes. However, most are lightweight background processes. Through testing, we determined that `cpu:2` provides a good balance - reserving enough resources to prevent contention while not over-allocating.

## How It Works

The plugin:
1. Scans all `go_test` rules during Gazelle's fix phase
2. Checks if the test imports `dbtest` (either directly via `deps` or indirectly via `embed`)
3. Adds `tags = ["cpu:2"]` if no existing `cpu:*` tag is present
