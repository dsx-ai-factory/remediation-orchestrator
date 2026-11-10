---
name: maestro-runbooks
description: "Use when working on files matching modules/runbooks/**/*.*. Applies Remediation Orchestrator runbook development guidelines."
---

<!-- Generated file: .agents/skills/maestro-runbooks/SKILL.md. Edit `.rules-source/` and run `bazel run //.rules-source:generate-rules`. -->

<!-- Source: .rules-source/maestro-runbooks.md -->
<a id="maestro-runbooks-development-rules"></a>

# Remediation Orchestrator Runbooks Development Rules

> Guidelines for developing Remediation Orchestrator runbooks, including naming conventions, testing patterns, result structures, and workflow integration. These rules ensure consistency and best practices across all runbook implementations.

## Core Principles

### Rule Updates
- **ALWAYS keep this rules file current** as patterns and practices evolve in the runbooks codebase
- When you see new patterns emerging or existing patterns changing, immediately update this file
- Review and refresh these rules when making significant changes to the runbooks architecture

## Development Workflow

### Essential Bazel Commands
**ALWAYS run these commands as part of your development workflow:**

```bash
# Test all runbooks to ensure no regressions
bazel test //modules/runbooks/...

# Update BUILD files and dependencies
bazel run //tools/gazelle

# Fix formatting
bazel run //tools/format
```

### When to Run
- **Before committing any changes** - ensure all tests pass
- **After adding new files** - gazelle will update BUILD files
- **After modifying imports** - gazelle will update dependencies
- **During development iterations** - catch issues early


### Package Structure
- All runbooks belong to the `runbooks` package
- Each major runbook gets its own file (e.g., `single_node_validation.go`, `triage_gpu.go`)
- Test files follow the `*_test.go` naming convention
- Use `types.go` for shared type definitions across runbooks

## Go Style Guide Adherence

### Naming Conventions
- **MUST follow the [Google Go Style Guide](https://google.github.io/styleguide/go) for all naming**
- Use `nodeID` not `nodeId` - acronyms and initialisms should be all caps
- Other examples: `clusterID`, `testID`, `slurmNodeID`, `bmcResetResult`
- Use consistent casing: `HTTPClient`, `URLPath`, `APIKey`, etc.

### Identifier Standards
- Use typed identifiers consistently: `NodeID`, `NodeHostname`, `SlurmNodeID`, `ClusterID`, `TestID`
- Follow Go conventions for receiver names, variable names, and function parameters
- Use descriptive names that clearly indicate purpose and type

## Function Naming and Structure

### Implementation Functions
- Implementation functions MUST follow the pattern: `<name>Impl(ctx workflow.Context, m *Module, args *<Name>Args) (*<Name>Result, error)`
- Examples: `singleNodeValidationImpl`, `triageGpuImpl`, `powerCycleNodeImpl`
- Implementation functions are internal and handle the actual workflow logic

### Public Runbook Functions
- Public runbook functions should be named descriptively (e.g., `triageDefaultProdRunbook`)
- They wrap implementation functions and provide the main entry point
- Follow pattern: `func <name>(ctx workflow.Context, runbookModule *Module, args *<Name>Args) (*<Name>Result, error)`

### Argument and Result Types
- Args structs: `type <Name>Args struct { config *ClusterConfig; nodeID NodeID; ... }`
- Result structs should use contextually appropriate fields:
  - Test suites: `type TestSuite<Name>Result struct { Healthy bool }`
  - Triage functions: `type Triage<Issue>Result struct { Healthy bool }`
  - Tests: `type <TestName>Result struct { ResultsReport *report.ResultsReport }`
  - Operations: Use descriptive fields like `PowerCycled bool`, `Present bool`, `Updated bool`
- Use consistent field naming: `config` for ClusterConfig, `nodeID` for NodeID (note the capitalization)
- **Avoid generic `Success bool`** - use fields that describe the actual outcome

## Standard Imports
Always include these standard imports:
```go
import (
    "fmt"
    "go.temporal.io/sdk/workflow"
)
```

Additional imports as needed:
- `"errors"` for error handling
- `"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"` for command execution

## Error Handling Patterns

### Error Wrapping
- ALWAYS wrap errors with context: `fmt.Errorf("failed to validate node: %w", err)`
- Use descriptive error messages that explain what operation failed
- Preserve the original error using `%w` verb

### Early Returns
- Use early returns for error conditions
- Validate inputs at the beginning of functions
- Return meaningful errors for invalid arguments

### Host Validation
- Always validate host presence before running operations:
```go
_, err := m.validateHostPresentImpl(ctx, m, &validateHostPresentArgs{
    config: args.config,
    nodeID: args.nodeID,
})
if err != nil {
    return nil, fmt.Errorf("node was not present: %w", err)
}
```

## Feature Flag Patterns

### Feature Flag Checking
- Use `args.config.IsFeatureEnabled(FeatureFlagName)` to check feature flags
- Feature flags control which test suites run
- Common feature flags: `FeatureFlagHealthcheck`, `FeatureFlagNvssvt`, `FeatureFlagEud`, `FeatureFlagFieldDiags`, `FeatureFlagSnstEnabled`

### Conditional Execution
```go
if args.config.IsFeatureEnabled(FeatureFlagHealthcheck) {
    result, err := m.testSuiteHealthValidationImpl(ctx, m, &TestSuiteHealthValidationArgs{
        config: args.config,
        nodeID: args.nodeID,
    })
    if err != nil {
        return nil, fmt.Errorf("failed to validate health check: %w", err)
    }
    // Handle result...
}
```

## Fail-Fast Logic

### Fail-Fast Implementation
- Support `failFast bool` parameter in Args structs when applicable
- If `failFast` is true and a test fails, return immediately without running subsequent tests
- If `failFast` is false, run all tests and aggregate health status

### Pattern Example
```go
if !result.Healthy {
    healthy = false
    if args.failFast {
        return &SingleNodeValidationResult{
            Healthy: healthy,
        }, nil
    }
}
```

## Testing Patterns

### Test Structure
- Use `testsuite.WorkflowTestSuite{}` for workflow testing
- Create table-driven tests with descriptive test cases
- Test both success and failure scenarios
- Include `t.Parallel()` for parallel test execution

### Workflow Context Testing
- **NEVER use mock or nil `workflow.Context`** - this breaks Temporal workflow testing
- **ALWAYS use proper Temporal test environment**: `testSuite.NewTestWorkflowEnvironment()`
- Execute workflows using `env.ExecuteWorkflow()` to get real workflow context
- Use `env.GetWorkflowResult()` to retrieve and validate results

### Proper Test Environment Pattern
```go
func TestMyRunbook(t *testing.T) {
    testSuite := &testsuite.WorkflowTestSuite{}

    for _, testCase := range testCases {
        t.Run(testCase.name, func(t *testing.T) {
            env := testSuite.NewTestWorkflowEnvironment()

            // Set up mocks for implementation functions
            mockModule := &Module{}
            mockModule.someImpl = func(ctx workflow.Context, m *Module, args *SomeArgs) (*SomeResult, error) {
                return testCase.mockResult, testCase.mockError
            }

            // Execute with real workflow context
            env.ExecuteWorkflow(func(ctx workflow.Context) (*MyResult, error) {
                return myRunbook(ctx, mockModule, testCase.args)
            })

            // Get and validate results
            var result *MyResult
            err := env.GetWorkflowResult(&result)
            // ... assertions
        })
    }
}
```

### Mock Implementation Pattern
```go
mockModule := &Module{}
mockModule.someImpl = func(ctx workflow.Context, m *Module, args *SomeArgs) (*SomeResult, error) {
    return testCase.mockResult, testCase.mockError
}
```

### Test Case Structure
```go
testCases := []struct {
    name         string
    args         *FunctionArgs
    mockBehavior *testBehavior  // Define expected mock results
    wantError    bool
    wantResult   *ExpectedResult
}{
    {
        name: "descriptive test case name",
        // ... test case fields
    },
}
```

### Error Testing
- Test error conditions explicitly
- Use `strings.Contains(err.Error(), expectedSubstring)` for error message validation
- Test both error and success paths
- **Never pass nil or mock workflow.Context** - always use Temporal test environment

## Command Execution

### Using Command Module
- Use `m.command.ExecuteCommand()` for running commands on nodes
- Standard pattern for command execution with proper error handling
- Set appropriate timeouts and environment variables

### Command Execution Pattern
```go
result, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
    NodeID:      string(args.nodeID),
    Command:     "some-command",
    Args:        []string{"arg1", "arg2"},
    Environment: envVars,
    Timeout:     timeout,
})
if err != nil {
    return nil, fmt.Errorf("failed to execute command: %w", err)
}
```

## Secret Handling

### Secret Access
- Access secrets through `maskedString` type to prevent accidental disclosure
- Use `.ClearText()` method to get actual secret values
- Secrets print as ">>>REDACTED<<<" by default

### Standard Secret Names
Use predefined constants:
- `SecretNameRedfishPassword`
- `SecretNameNVCRToken`
- `SecretNameWfrunAWSAccessKeyID`
- etc.

## Configuration Patterns

### ClusterConfig Usage
- Pass `*ClusterConfig` in Args structs as `config` field
- Use `config.IsFeatureEnabled()` for feature flag checks
- Access image configurations: `config.HealthImage`, etc.
- Use `config.SafeHostSlurm*` fields for host safety validation

### Node Identification
- Use typed identifiers: `NodeID`, `NodeHostname`, `SlurmNodeID`, `ClusterID`, `TestID`
- Consistent parameter naming: `nodeID NodeID` in Args structs (note the capitalization following Go style guide)

## Result Patterns

### Context-Specific Result Fields
- **Test suites should return `Healthy bool`** - indicates whether the test suite passed health validation
- **Triage functions should return `Healthy bool`** - indicates whether the system is healthy after triage attempt
- **Tests should return `ResultsReport`** - provides detailed test execution results and outcomes
- **Other runbooks should return values that make contextual sense** - not generic `Success bool`
- **Avoid generic `Success bool`** - many current runbooks using this pattern are incorrect

### Test Suite Results
```go
type TestSuite<Name>Result struct {
    Healthy bool  // Whether the test suite indicates the system is healthy
}
```

### Triage Results
```go
type Triage<Issue>Result struct {
    Healthy bool  // Whether the system is healthy after triage attempt
}
```

### Test Results
```go
type <TestName>Result struct {
    ResultsReport *report.ResultsReport  // Detailed test execution report
}
```

### Operational Results
Choose result fields that match the operation's purpose:
```go
// Power operations
type PowerCycleNodeResult struct {
    PowerCycled bool
    Reachable   bool
}

// Validation operations
type ValidateHostPresentResult struct {
    Present bool
    HostInfo string
}

// Configuration operations
type UpdateSlurmDbResult struct {
    Updated bool
    NewState string
}
```

### Starlark Integration
- Implement `Attrs() scriptrt.StarDict` method for result structs that need Starlark exposure
- Use `scriptrt.MakeStarValue()` for field descriptions

## Triage Function Patterns

### Triage Structure
- Triage functions attempt to fix issues and return health status after the attempt
- Pattern: `func triage<Issue>(ctx workflow.Context, m *Module, args *Triage<Issue>Args) (*Triage<Issue>Result, error)`
- Common triage operations: power cycle, BMC reset, firmware reset, health checks
- **Triage functions should return `Healthy bool`**, not `Success bool`

### Triage Result Pattern
```go
type Triage<Issue>Result struct {
    Healthy bool  // Whether system is healthy after triage attempt
}
```

### Example Triage Implementation
```go
func triageGpu(ctx workflow.Context, m *Module, args *TriageGpuArgs) (*TriageGpuResult, error) {
    result, err := m.testSuiteFieldDiagsImpl(ctx, m, &TestSuiteFieldDiagsArgs{
        config:   args.config,
        nodeID:   args.nodeID,
        failFast: false,
    })
    if err != nil {
        return nil, err
    }

    return &TriageGpuResult{
        Healthy: result.Healthy,  // ✅ Pass through Healthy, not Success
    }, nil
}
```

## Common Anti-Patterns to Avoid

### Don't
- Mix workflow logic with pure business logic
- Skip error wrapping - always provide context
- Ignore feature flags when they should control execution
- Use bare strings for node/cluster identifiers (use typed IDs)
- Skip input validation
- Return success when operations actually failed
- Use implementation functions directly (they should be internal)
- Use `nodeId` instead of `nodeID` (violates Go style guide for acronyms)
- Use generic `Success bool` fields - use contextually appropriate field names
- Use `Success bool` in triage functions - they should return `Healthy bool`

### Do
- Wrap all errors with descriptive context
- Validate all inputs at function start
- Use typed identifiers consistently with proper Go naming (e.g., `nodeID`, `clusterID`)
- Support fail-fast patterns when appropriate
- Test both success and failure scenarios thoroughly
- Follow the Impl function pattern for internal implementations
- Use feature flags to control test execution
- Always validate host presence before operations
- Follow the [Google Go Style Guide](https://google.github.io/styleguide/go) for all naming conventions
- Use contextually appropriate result fields: `Healthy bool` for test suites and triage functions, `ResultsReport` for tests, descriptive fields for operations

## Documentation Standards

### Function Comments
- Document public functions with clear descriptions
- Include parameter descriptions for complex Args structs
- Document return values and error conditions
- Example:
```go
// SingleNodeValidation validates a single node through multiple test suites.
// Args:
//   - config: ClusterConfig for test configuration
//   - nodeID: The node identifier to validate
//   - failFast: Whether to stop on first failure
//
// Returns:
//   - SingleNodeValidationResult: Contains health status
//   - error: Any error that occurred during validation
```

### Code Organization
- Group related constants together (secrets, feature flags, etc.)
- Order functions logically (public before private, main flow before helpers)
- Keep files focused on a single runbook or related functionality

This rules file should be updated whenever new patterns emerge or existing patterns change in the runbooks codebase.
