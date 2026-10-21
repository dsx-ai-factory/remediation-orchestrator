# Multi-Connection Support for Jira Simulator

## Overview

The Jira simulator now supports multiple isolated connections, allowing you to run multiple Jira simulator instances simultaneously, each with its own independent data set.

## Key Changes

### 1. Connection-Based Architecture

Each simulator instance is identified by a `ConnectionName` and operates completely independently:
- Separate HTTP servers (different ports)
- Isolated in-memory storage (issues, comments, attachments, etc.)
- Independent static data (projects, fields, workflows)
- Separate ID counters

### 2. New API

```go
// Create simulator with connection name
sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)

// Get connection name
name := sim.GetConnectionName()

// Available connections
connections := jirasim.AvailableConnections()
```

### 3. Connection Validation

The simulator validates connection names on creation:

```go
sim, err := jirasim.NewJiraSimulator("invalid")
// Error: unknown connection "invalid", available connections: [test]
```

## Available Connections

Currently available:
- **`ConnectionTest`** (`"test"`) - Default test connection with TEST and DEMO projects

## Static Data Organization

Static data is now organized by connection and type:

```
static/
  test/                      # "test" connection data
    fields/
      fields.json            # Field definitions
    projects/
      TEST.json              # TEST project
      DEMO.json              # DEMO project
    issuetypes/
      bug.json               # Bug workflow
      task.json              # Task workflow
      story.json             # Story workflow
      epic.json              # Epic workflow
      subtask.json           # Sub-task workflow
```

## Usage Examples

### Single Simulator

```go
func TestJiraIntegration(t *testing.T) {
    sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
    if err != nil {
        t.Fatalf("Failed to create simulator: %v", err)
    }
    
    address, err := sim.Start(t)
    if err != nil {
        t.Fatalf("Failed to start simulator: %v", err)
    }
    
    // Use simulator at address
    // e.g., http://127.0.0.1:12345
}
```

### Multiple Simulators

```go
func TestMultipleJiraInstances(t *testing.T) {
    // Create two independent simulators
    sim1, _ := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
    sim2, _ := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
    
    // Start both
    addr1, _ := sim1.Start(t)
    addr2, _ := sim2.Start(t)
    
    // They run on different ports
    // Data in sim1 is completely isolated from sim2
    // Each starts with fresh TEST and DEMO projects
}
```

### Testing Isolation

```go
func TestDataIsolation(t *testing.T) {
    sim1, _ := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
    sim2, _ := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
    
    addr1, _ := sim1.Start(t)
    addr2, _ := sim2.Start(t)
    
    // Create issue in sim1
    createIssue(addr1, "Issue in sim1")
    
    // Create issue in sim2
    createIssue(addr2, "Issue in sim2")
    
    // Each simulator has exactly 1 issue
    // They don't see each other's data
    issues1 := searchIssues(addr1) // Returns 1 issue
    issues2 := searchIssues(addr2) // Returns 1 issue
    
    // Both have issue key "TEST-1" (independent counters)
}
```

## Adding New Connections

Every connection other than `test` is a directory of fixture files that a package embeds and registers with `jirasim.RegisterConnection` from its `init()` function. A build offers the connection only when it imports that package.

### 1. Create the Fixture Files

Import them from a real Jira server with the `jirasim-import` CLI tool, using `--output` to write them into your package:

```bash
export JIRA_URL="https://your-company.atlassian.net"
export JIRA_EMAIL="your-email@company.com"
export JIRA_API_TOKEN="your-api-token"

bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="prod" \
  --projects="BACKEND,FRONTEND" \
  --output="path/to/myfixtures"
```

See the [Import Tool Documentation](cmd/jirasim-import/README.md) or [Quick Start Guide](cmd/jirasim-import/QUICKSTART.md) for details.

Or create them by hand, laid out like `static/test`:
- `prod/serverinfo.json` - Response of the `serverInfo` endpoint
- `prod/fields/fields.json` - Field definitions array
- `prod/projects/MAIN.json` - One file per project (named by project key)
- `prod/issuetypes/bug.json`, `task.json`, etc. - Workflow definitions

### 2. Register the Connection

```go
package myfixtures

import (
    "embed"
    "io/fs"

    "github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim"
)

//go:embed prod
var fixtures embed.FS

func init() {
    fsys, err := fs.Sub(fixtures, "prod")
    if err != nil {
        panic(err)
    }
    jirasim.RegisterConnection("prod", fsys)
}
```

Run gazelle to list the fixture files in the package's `embedsrcs`.

### 3. Import the Package in Tests

Blank-import the package in every test that uses the connection, then create the simulator by name:

```go
sim, err := jirasim.NewJiraSimulator("prod")
```

## Implementation Details

### Files Changed

1. **`connections.go`** (new) - Connection types and validation
2. **`simulator.go`** - Added `connectionName` field, updated `NewJiraSimulator()`
3. **`static_data.go`** - Connection-based data loading
4. **`BUILD.bazel`** - Updated embedded file paths
5. **`README.md`** - Documentation updates
6. **Tests** - Updated to use `ConnectionTest`

### Key Structures

```go
type ConnectionName string

type JiraSimulator struct {
    connectionName ConnectionName  // New field
    // ... other fields ...
}

func NewJiraSimulator(connectionName ConnectionName) (*JiraSimulator, error)
func (s *JiraSimulator) GetConnectionName() ConnectionName
func RegisterConnection(name ConnectionName, fsys fs.FS)
func ValidateConnectionName(name ConnectionName) error
func AvailableConnections() []ConnectionName
```

## Migration Guide

### For Existing Code

Before:
```go
sim, err := jirasim.NewJiraSimulator()
```

After:
```go
sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
```

That's the only change needed! All other APIs remain the same.

### For New Features

When adding new test scenarios that need different Jira configurations:

1. Add a new connection as described in [Adding New Connections](#adding-new-connections)
2. Use it in tests:
   ```go
   sim, _ := jirasim.NewJiraSimulator("prod")
   ```

## Testing

All tests verify:
- ✅ Single simulator creation with valid connection
- ✅ Multiple simulators running simultaneously
- ✅ Data isolation between simulators
- ✅ Invalid connection name rejection
- ✅ Connection name retrieval
- ✅ Static data loading per connection

Run tests:
```bash
bazel test //integration/sim/jirasim:jirasim_test
```

## Benefits

1. **Parallel Testing** - Run multiple test scenarios simultaneously with different Jira configurations
2. **Data Isolation** - No cross-contamination between test runs
3. **Flexibility** - Easy to add new Jira configurations for different test scenarios
4. **Type Safety** - Connection names are typed constants, not magic strings
5. **Clear Errors** - Invalid connections fail fast with helpful error messages
6. **No Breaking Changes** - Existing tests only need to add connection parameter

## Future Enhancements

Potential additions:
- Connection pooling/reuse within test suites
- Connection cloning (create new connection from existing template)
- Connection-specific configuration overrides
