# Quick Start: Importing from Jira

This guide shows you how to quickly import configuration from a real Jira server and use it in the simulator.

## Step 1: Get Jira API Token

1. Go to https://id.atlassian.com/manage-profile/security/api-tokens
2. Click "Create API token"
3. Name it (e.g., "Jira Simulator Import")
4. Copy the token

## Step 2: Set Environment Variables

```bash
export JIRA_URL="https://your-company.atlassian.net"
export JIRA_EMAIL="your-email@company.com"
export JIRA_API_TOKEN="paste-your-token-here"
```

## Step 3: Preview the Import (Dry Run)

```bash
cd /path/to/breakfix-workflows

# Preview what will be imported
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="myteam" \
  --output="path/to/myfixtures" \
  --projects="MYPROJECT" \
  --dry-run
```

Output will show:
```
Fetching fields...
  ✓ Found 42 fields

Fetching projects...
  ✓ Found 1 project(s)
    - MYPROJECT (My Project)

Fetching workflows...
  Fetching transitions for Bug...
    ✓ Found 8 transitions
  Fetching transitions for Story...
    ✓ Found 6 transitions

[DRY RUN] Would write:
  - fields/fields.json (42 fields)
  - projects/MYPROJECT.json
  - issuetypes/bug.json
  - issuetypes/story.json
```

## Step 4: Run the Import

If the dry run looks good, import for real:

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="myteam" \
  --output="path/to/myfixtures" \
  --projects="MYPROJECT"
```

Output:
```
Importing Jira configuration from https://your-company.atlassian.net
Connection name: myteam
Project filter: [MYPROJECT]

Fetching fields...
  ✓ Found 42 fields

Fetching projects...
  ✓ Found 1 project(s)
    - MYPROJECT (My Project)

Fetching workflows...
  Fetching transitions for Bug...
    ✓ Found 8 transitions
  Fetching transitions for Story...
    ✓ Found 6 transitions

Writing files...
  ✓ fields/fields.json
  ✓ projects/MYPROJECT.json
  ✓ issuetypes/bug.json (issue type ID: 1)
  ✓ issuetypes/story.json (issue type ID: 3)

Import completed successfully!
Files written to: path/to/myfixtures/myteam/

Next steps:
1. Review the generated files
2. Embed the directory in a package that registers it with jirasim.RegisterConnection from init()
3. Blank-import that package in the tests that use the connection
```

## Step 5: Integrate with Simulator

Embed the imported directory in a package that calls `jirasim.RegisterConnection` from its `init()` function, as described in [Adding New Connections](../../CONNECTIONS.md#adding-new-connections). Pass `--output` to the import to write the files into that package.

## Step 6: Use in Tests

```go
import (
	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim"

	_ "path/to/myfixtures" // registers the myteam connection
)

func TestWithRealJiraConfig(t *testing.T) {
	// Create simulator with imported configuration
	sim, err := jirasim.NewJiraSimulator("myteam")
	if err != nil {
		t.Fatalf("Failed to create simulator: %v", err)
	}
	
	address, err := sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start simulator: %v", err)
	}
	
	// Now you have a Jira simulator that matches your real environment!
	// Test your integration code against it
}
```

## Common Scenarios

### Import Multiple Projects

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="company" \
  --output="path/to/myfixtures" \
  --projects="BACKEND,FRONTEND,OPS"
```

### Import All Projects

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="company-full" \
  --output="path/to/myfixtures"
# Omit --projects to import everything
```

### Update Existing Connection

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="myteam" \
  --output="path/to/myfixtures" \
  --projects="MYPROJECT" \
  --force
```

### Debug with Verbose Output

See exactly what API calls are being made:

```bash
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="myteam" \
  --output="path/to/myfixtures" \
  --projects="MYPROJECT" \
  --verbose
```

This shows:
- Every API URL being called
- HTTP response codes and sizes
- Useful for troubleshooting connectivity issues

### Test Against Staging

```bash
export JIRA_URL="https://company-staging.atlassian.net"
export JIRA_EMAIL="staging-admin@company.com"
export JIRA_API_TOKEN="staging-token"

bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="staging" \
  --output="path/to/myfixtures" \
  --projects="STAGETEST"
```

## Tips

1. **Start with one project**: Import a single project first to test the workflow
2. **Use dry-run**: Always preview before importing
3. **Keep credentials safe**: Use environment variables, never commit tokens
4. **Review generated files**: Check the JSON files before integrating
5. **Update regularly**: Re-import when your Jira configuration changes

## Troubleshooting

### Missing Projects

If the tool doesn't find your projects:
- Check the project keys are correct (case-sensitive)
- Verify your API token has access to those projects
- Try without `--projects` to see all available projects

### Permission Denied

If you get 403 errors:
- Verify the API token has project read permissions
- Check if the projects are private/restricted
- Try with an admin account

### Already Exists Error

If the connection name is taken:
- Use `--force` to overwrite
- Or choose a different connection name

## Next Steps

- Read the [full documentation](README.md)
- Learn about [connections](../../CONNECTIONS.md)
- See [simulator README](../../README.md)
