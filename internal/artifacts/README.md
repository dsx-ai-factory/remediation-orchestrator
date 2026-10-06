<a id="maestro-host-binaries"></a>

# Remediation Orchestrator Host Binaries

Work units as immutable, platform-independent binaries that can be distributed and executed across heterogeneous datacenter infrastructure.

## The Problem

Workflows orchestrate operations across multiple datacenters at scale. Individual datacenters are homogeneous, but across the fleet, architectures vary: some run linux_x86_64, others linux_arm64. A single workflow may need to execute diagnostics, validations, or remediation across this heterogeneous infrastructure. Managing platform-specific scripts, cross-compilation, deployment and version consistency across many deployments creates complexity that workflow authors shouldn't need to handle.

## The Pattern

Write a Go package implementing `BinaryRunner`:

```go
package gpu_diagnostic

import "github.com/dsx-ai-factory/remediation-orchestrator/internal/artifacts/runner"

type diagnostic struct{}

func NewBinary() runner.BinaryRunner {
    return &diagnostic{}
}

func (d *diagnostic) Run() error {
    // Work logic here
    return nil
}
```

Register it in [`host_binaries.bzl`](../../host_binaries.bzl):

```python
_HOST_BINARY_BASES = [
    "//internal/artifacts/examples/hello:hello_bin",
    "//path/to/gpu_diagnostic:gpu_diagnostic_bin",
]
```

Run gazelle

```shell
$ bazel run //tools/gazelle
```

The build system handles the rest:
- Generates `main.go` wrapper calling your `NewBinary()` function
- Cross-compiles for all supported platforms
- Packages binaries into container layers at `/host_binaries/{package}/{name}_bin_{platform}`
- Computes SHA256 checksums for content addressing
- Builds registry index mapping `(name, platform) -> checksum`

## What You Get

**Content-Addressed Distribution**: Binaries are referenced by SHA256 checksums. A workflow requesting `gpu_diagnostic` gets resolved to a specific checksum for the target platform. That checksum never changes. Caching works at every layer because content addresses guarantee immutability.

**Platform Transparency**: Workflows reference work units by name. The registry resolves to the correct platform binary. No conditional logic for architecture differences. Heterogeneous infrastructure becomes homogeneous from the workflow's perspective.

**Incremental Development**: Add a work unit by writing a Go package with `NewBinary()` and registering it in `host_binaries.bzl`. The build system compiles for all platforms, packages it, and makes it available in the registry.

**Composable Units**: Each binary is a focused, single-purpose work unit. Workflows can compose them as needed, executing diagnostics, validations, and remediation tasks in sequence or parallel across the fleet.

## The Value

You write focused Go packages and register them in a single file. The build system cross-compiles, packages, checksums, and exposes them through a content-addressable registry. Workflows can reference work units by name and the system handles platform resolution and distribution.

The complexity lives in the build system. The pattern keeps it simple.
