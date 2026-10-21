# Jira Simulator Import Tool

A CLI tool to import configuration from a real Jira server and generate static data files for the Jira simulator.

## Overview

This tool connects to a real Jira server, fetches its configuration (fields, projects, issue types, workflows), and generates the static JSON files needed to create a new simulator connection.

## Installation

Build the tool:

```bash
bazel build //integration/sim/jirasim/cmd/jirasim-import
```

The binary will be available at:
```
out/bin/integration/sim/jirasim/cmd/jirasim-import/jirasim-import_/jirasim-import
```

Or run directly with Bazel:
```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- [flags]
```

## Authentication

The tool requires Jira credentials to access the API. You can provide them via:

### Environment Variables (Recommended)

```bash
export JIRA_URL="https://your-company.atlassian.net"
export JIRA_EMAIL="your-email@company.com"
export JIRA_API_TOKEN="your-api-token"
```

To create an API token:
1. Go to https://id.atlassian.com/manage-profile/security/api-tokens
2. Click "Create API token"
3. Give it a name and copy the token

### Command-Line Flags

```bash
jirasim-import --url="https://your-company.atlassian.net" \
               --email="your-email@company.com" \
               --token="your-api-token" \
               --connection="myconn" \
               --output="path/to/myfixtures"
```

## Usage

### Basic Import

Import all projects from a Jira server:

```bash
export JIRA_URL="https://your-company.atlassian.net"
export JIRA_EMAIL="your-email@company.com"
export JIRA_API_TOKEN="your-api-token"

bazel run //integration/sim/jirasim/cmd/jirasim-import -- --connection="prod" --output="path/to/myfixtures"
```

### Import Specific Projects

Import only specific projects:

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="myteam" \
  --output="path/to/myfixtures" \
  --projects="MYTEAM,SHARED"
```

### Dry Run

Preview what would be imported without writing files:

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="staging" \
  --output="path/to/myfixtures" \
  --projects="STAGE" \
  --dry-run
```

### Custom Output Directory

Specify a different output directory:

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="test" \
  --output="/tmp/jira-static"
```

### Overwrite Existing Connection

Force overwrite if connection already exists:

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="prod" \
  --output="path/to/myfixtures" \
  --force
```

### Verbose Mode

Show detailed information including API call URLs:

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="prod" \
  --output="path/to/myfixtures" \
  --projects="TEST" \
  --verbose
```

Output will include:
```
Fetching fields...
  → GET https://company.atlassian.net/rest/api/3/field
  ← HTTP 200 (15234 bytes)
  ✓ Found 42 fields

Fetching projects...
  → GET https://company.atlassian.net/rest/api/3/project?expand=issueTypes
  ← HTTP 200 (8912 bytes)
  ✓ Found 1 project(s)
    - TEST (Test Project)

Fetching workflows...
  Fetching transitions for Bug...
  → GET https://company.atlassian.net/rest/api/3/project/TEST/statuses
  ← HTTP 200 (4521 bytes)
    ✓ Found 8 transitions
```

## Command-Line Flags

| Flag | Description | Default |
|------|-------------|---------|
| `--connection` | Connection name (required) | - |
| `--url` | Jira server URL | `$JIRA_URL` |
| `--email` | Jira email | `$JIRA_EMAIL` |
| `--token` | Jira API token | `$JIRA_API_TOKEN` |
| `--projects` | Comma-separated project keys to include | All projects |
| `--output` | Output directory for static files (required) | - |
| `--dry-run` | Preview without writing files | `false` |
| `--force` | Overwrite existing connection | `false` |
| `--verbose` | Print detailed information including API URLs | `false` |

## What Gets Imported

### 1. Fields

All field definitions from the Jira instance:
- Standard fields (summary, description, status, etc.)
- Custom fields with their schemas
- Field metadata (searchable, orderable, etc.)

### 2. Projects

For each project:
- Project metadata (key, name, description, ID)
- Project lead information
- Avatar URLs
- Project type and style
- Associated issue types
- Project components (ID, name, description)

### 3. Issue Types

For each issue type in each project:
- Issue type metadata (ID, name, description)
- Icon URLs
- Subtask flag
- Hierarchy level

### 4. Workflows

Simplified workflow transitions for each issue type:
- All available statuses
- Valid transitions between statuses
- Status categories
- Transition metadata

Note: Workflows are simplified to focus on valid state transitions. Complex workflow rules and conditions are not imported.

## Output Files

The tool creates files in `{output}/{connection_name}/`:

```
{output}/
  {connection_name}/
    fields/
      fields.json              # All field definitions
    projects/
      PROJ1.json               # Project 1 configuration
      PROJ2.json               # Project 2 configuration
    issuetypes/
      bug.json                 # Bug workflow transitions
      task.json                # Task workflow transitions
      story.json               # Story workflow transitions
      epic.json                # Epic workflow transitions
      ...                      # Other issue type workflows
```

## Integration with Simulator

After importing, follow these steps to use the new connection:

### 1. Register the Connection

Embed the imported directory in a package that calls `jirasim.RegisterConnection` from its `init()` function, as described in [Adding New Connections](../../CONNECTIONS.md#adding-new-connections). Pass `--output` to write the files into that package.

### 2. Use in Tests

Blank-import the package in the test, then create the simulator by name:

```go
sim, err := jirasim.NewJiraSimulator("prod")
```

## Examples

### Import Production Jira Config

```bash
# Set up environment
export JIRA_URL="https://company.atlassian.net"
export JIRA_EMAIL="admin@company.com"  
export JIRA_API_TOKEN="ATT..."

# Preview what would be imported
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="prod" \
  --output="path/to/myfixtures" \
  --projects="BACKEND,FRONTEND,PLATFORM" \
  --dry-run

# If it looks good, import for real
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="prod" \
  --output="path/to/myfixtures" \
  --projects="BACKEND,FRONTEND,PLATFORM"
```

### Import Staging Environment

```bash
export JIRA_URL="https://company-staging.atlassian.net"
export JIRA_EMAIL="test@company.com"
export JIRA_API_TOKEN="ATT..."

bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="staging" \
  --output="path/to/myfixtures" \
  --projects="STAGETEST"
```

### Import for Team-Specific Testing

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="ml-team" \
  --output="path/to/myfixtures" \
  --projects="MLOPS,MLDATA" \
  --url="https://company.atlassian.net" \
  --email="ml-admin@company.com" \
  --token="$ML_JIRA_TOKEN"
```

## Limitations

1. **Simplified Workflows**: Complex workflow rules, validators, and post-functions are not imported
2. **No Historical Data**: Only configuration is imported, not existing issues or comments
3. **No Users**: User data is not imported (simulator uses mock users)
4. **Permissions**: The API token needs read access to projects, fields, and workflows
5. **Rate Limiting**: May be slow for servers with many projects/issue types

## Troubleshooting

### Authentication Errors

```
Error: HTTP 401: Unauthorized
```

- Verify your API token is correct
- Check that your email matches the Atlassian account
- Ensure the token hasn't expired

### Permission Errors

```
Error: HTTP 403: Forbidden
```

- Verify you have read access to the projects
- Check project visibility settings
- Try with a different user account

### Connection Already Exists

```
Error: connection "prod" already exists
```

- Use `--force` to overwrite
- Or choose a different connection name
- Or manually delete the existing directory

### No Projects Found

```
Error: no projects found matching filter
```

- Check project keys are correct (case-sensitive)
- Verify you have access to those projects
- Try without `--projects` filter to see all available projects

## Development

To modify the importer:

1. Edit `integration/sim/jirasim/importer/importer.go`
2. Edit `integration/sim/jirasim/cmd/jirasim-import/main.go` for CLI changes
3. Build and test:
   ```bash
   bazel build //integration/sim/jirasim/cmd/jirasim-import
   bazel test //integration/sim/jirasim/importer:importer_test
   ```

## See Also

- [Jira Simulator README](../../README.md)
- [Connection Documentation](../../CONNECTIONS.md)
- [Jira REST API v3 Documentation](https://developer.atlassian.com/cloud/jira/platform/rest/v3/)
