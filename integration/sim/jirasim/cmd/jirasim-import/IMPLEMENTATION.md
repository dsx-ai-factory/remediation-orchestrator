# Jira Import Tool Implementation

## Overview

The `jirasim-import` tool automates the process of creating new simulator connections by fetching configuration from real Jira servers.

## Architecture

### Components

```
integration/sim/jirasim/cmd/jirasim-import/
  ├── main.go                    # CLI entry point
  ├── BUILD.bazel                # Build configuration
  ├── README.md                  # Full documentation
  ├── QUICKSTART.md              # Quick start guide
  └── IMPLEMENTATION.md          # This file

integration/sim/jirasim/importer/
  ├── importer.go                # Core import logic
  └── BUILD.bazel                # Build configuration
```

### Data Flow

```
Real Jira Server
       ↓
   [API Calls]
       ↓
  Importer Package
       ↓
  JSON Files
       ↓
  {output}/{connection}/
```

## Implementation Details

### 1. CLI Interface (main.go)

**Purpose**: Provide user-friendly command-line interface

**Key Features**:
- Flag parsing with sensible defaults
- Environment variable support
- Input validation
- User-friendly output
- Post-import instructions

**Flags**:
- `--connection` (required) - Connection name
- `--url` - Jira URL (or `$JIRA_URL`)
- `--email` - Jira email (or `$JIRA_EMAIL`)
- `--token` - API token (or `$JIRA_API_TOKEN`)
- `--projects` - Project filter (comma-separated)
- `--output` (required) - Output directory
- `--dry-run` - Preview mode
- `--force` - Overwrite existing
- `--verbose` - Print API call details

### 2. Importer Package (importer.go)

**Purpose**: Core logic for fetching and converting Jira data

**Key Methods**:

#### Import()
Main orchestration method that:
1. Validates connection doesn't exist (or --force)
2. Fetches fields
3. Fetches projects (with filtering)
4. Fetches workflows for each issue type
5. Writes JSON files (or dry-run preview)

#### fetchFields()
- Calls: `GET /rest/api/3/field`
- Returns: Array of field definitions
- Includes: Standard and custom fields with schemas

#### fetchProjects()
- Calls: `GET /rest/api/3/project?expand=issueTypes`
- Returns: Array of projects with embedded issue types
- Includes: Project metadata, issue types, avatars

#### fetchTransitions()
- Calls: `GET /rest/api/3/project/{key}/statuses`
- Returns: Simplified workflow transitions
- Logic: Builds transition graph from status list
- Includes: Status metadata, valid transitions

#### Workflow Simplification
Real Jira workflows are complex with validators, conditions, and post-functions. The importer simplifies them to focus on valid state transitions:

- **Each status** can transition to:
  - Itself (stay in current state)
  - Next status (forward progression)
  - Previous status (backward/reopen)

Example for Bug workflow (Open → In Progress → Closed):
```json
{
  "from": {"id": "1", "name": "Open"},
  "targets": [
    {"id": "t0", "name": "Keep Open", "to": {"id": "1", "name": "Open"}},
    {"id": "t0_to_1", "name": "Move to In Progress", "to": {"id": "2", "name": "In Progress"}}
  ]
}
```

### 3. Authentication

Uses HTTP Basic Auth with email + API token:
```go
req.SetBasicAuth(imp.config.Email, imp.config.APIToken)
```

This is the recommended approach for Atlassian Cloud APIs.

### 4. Error Handling

**Pre-flight checks**:
- Connection already exists → Error (unless --force)
- Missing credentials → Error with helpful message
- Invalid URL → Error before any API calls

**API errors**:
- 401 Unauthorized → Check credentials
- 403 Forbidden → Check permissions
- Other HTTP errors → Show status and body

**Graceful degradation**:
- Warning if transitions can't be fetched
- Continues with other issue types
- Partial success is allowed

### 5. Verbose Logging

When `--verbose` flag is enabled, the tool prints:
- Each API URL before making the request
- HTTP status code and response size after request

Format:
```
  → GET https://company.atlassian.net/rest/api/3/field
  ← HTTP 200 (15234 bytes)
```

This is useful for:
- Debugging connectivity issues
- Understanding API call sequence
- Verifying correct endpoints are called
- Monitoring rate limit approach

### 6. Output Format

All files are written as pretty-printed JSON:
```go
json.MarshalIndent(data, "", "  ")
```

**Naming conventions**:
- Fields: `fields.json`
- Projects: `project_{KEY}.json`
- Workflows: `{issuetype_name}.json` (lowercase, underscores)

## API Endpoints Used

| Endpoint | Purpose | Params |
|----------|---------|--------|
| `GET /rest/api/3/field` | Fetch all fields | None |
| `GET /rest/api/3/project` | List projects | `expand=issueTypes` |
| `GET /rest/api/3/project/{key}/statuses` | Get statuses per issue type | None |

## Data Transformations

### Fields
- **Input**: Jira field array
- **Output**: Same format (pass-through)
- **Notes**: Includes all metadata, schemas, custom fields

### Projects
- **Input**: Project objects with embedded issue types
- **Output**: Same format with cleanup
- **Notes**: Preserves all metadata, avatars, project settings

### Workflows
- **Input**: Status list per issue type
- **Output**: Transition graph
- **Transformation**:
  1. Get all statuses for issue type
  2. Build transition graph (status → [next, prev, self])
  3. Format as workflow transitions
  4. Add status metadata

## Testing Strategy

### Manual Testing
```bash
# Test with dry-run
bazel run //integration/sim/jirasim/cmd/jirasim-import -- \
  --connection="test" \
  --output="path/to/myfixtures" \
  --projects="TEST" \
  --url="https://example.atlassian.net" \
  --email="test@example.com" \
  --token="fake-token" \
  --dry-run

# Should fail with connection error (expected)
```

### Integration Testing
1. Import from real Jira
2. Add to simulator
3. Create test that uses the new connection
4. Verify simulator works with real config

### Unit Testing (Future)
Could add tests for:
- URL validation
- Project filtering
- Workflow transformation
- JSON formatting
- Error handling

## Performance Considerations

### API Calls
- Sequential (not parallel) to avoid rate limits
- Timeout: 30 seconds per request
- No retry logic (fail fast)

### Memory
- All data held in memory before writing
- Large instances (100+ projects) may use significant memory
- Consider streaming writes for very large imports

### Rate Limiting
- Atlassian Cloud: ~100 requests/minute per IP
- Tool makes ~3 + N requests (N = number of issue types)
- Example: 10 projects × 5 issue types = ~53 requests
- Should complete well under rate limit

## Security Considerations

### Credentials
- **Never log** API tokens
- Accept via env vars (preferred) or flags
- No credential storage or caching
- Prompt user to use env vars

### Output
- Static data only (no secrets)
- No user PII (emails, names are mock data)
- Project metadata is public in most orgs

### Network
- HTTPS only (enforced by Atlassian)
- No certificate validation bypass
- Standard Go HTTP client

## Limitations

### Not Imported
- Historical issues/comments
- User accounts
- Board configurations
- Custom workflow rules/validators
- Post-functions
- Workflow properties
- Advanced roadmaps/plans
- Automation rules

### Simplified
- Workflows (only basic transitions)
- Permissions (simulator is permissive)
- Field configurations per project
- Screen schemes

### Assumptions
- Atlassian Cloud (not Server/Data Center)
- REST API v3
- Email + API token authentication
- English field/status names

## Future Enhancements

### High Priority
- [ ] Parallel API calls for better performance
- [ ] Progress bar for long-running imports
- [ ] Validation of generated JSON
- [ ] Generate the package that registers the imported connection

### Medium Priority
- [ ] Support for Jira Server/Data Center
- [ ] OAuth authentication
- [ ] Sample issue import
- [ ] Field configuration per project
- [ ] Custom workflow rules (basic)
- [ ] Incremental updates (only changed data)

### Low Priority
- [ ] Board configuration import
- [ ] Advanced roadmap schemas
- [ ] Full workflow rule support
- [ ] User import with anonymization
- [ ] Attachment samples

## Maintenance

### When to Update

Update the import tool when:
1. Jira REST API v3 changes
2. Simulator data format changes
3. New Jira features need support
4. Bug reports from users

### Version Compatibility

- **Jira Cloud**: REST API v3 (current)
- **Go**: 1.21+ (for workspace module support)
- **Simulator**: Current version only

### Breaking Changes

If the import tool or simulator data format changes:
1. Document in CHANGELOG
2. Update version in tool output
3. Provide migration guide
4. Keep old format support for 1 release

## Support

### Troubleshooting Guide

See [README.md](README.md) for common issues and solutions.

### Getting Help

1. Check documentation:
   - [README.md](README.md) - Full docs
   - [QUICKSTART.md](QUICKSTART.md) - Quick start
   - This file - Implementation details

2. Check simulator docs:
   - [Simulator README](../../integration/sim/jirasim/README.md)
   - [Connections](../../integration/sim/jirasim/CONNECTIONS.md)

3. Common issues:
   - Authentication → Check API token
   - Permissions → Check project access
   - Connection exists → Use --force
   - Rate limits → Wait and retry

## Development Workflow

### Making Changes

1. Edit source files:
   - `integration/sim/jirasim/integration/sim/jirasim/cmd/jirasim-import/main.go` - CLI changes
   - `integration/sim/jirasim/importer/importer.go` - Logic changes

2. Build:
   ```bash
   bazel build //integration/sim/jirasim/cmd/jirasim-import
   ```

3. Test:
   ```bash
   # Dry run test
   bazel run //integration/sim/jirasim/cmd/jirasim-import -- --connection=test --output=path/to/myfixtures --dry-run --url=... --email=... --token=...
   ```

4. Update docs:
   - README.md for user-facing changes
   - IMPLEMENTATION.md for technical changes
   - QUICKSTART.md for workflow changes

5. Test integration:
   ```bash
   # Full import → simulator integration test
   bazel run //integration/sim/jirasim/cmd/jirasim-import -- ...
   # Then follow integration steps and test
   bazel test //integration/sim/jirasim:jirasim_test
   ```

### Release Checklist

- [ ] All tests pass
- [ ] Documentation updated
- [ ] Examples tested
- [ ] Breaking changes documented
- [ ] Version bumped (if applicable)
- [ ] CHANGELOG updated

## Metrics

### Success Metrics
- Time to import (should be < 1 min for typical usage)
- API calls made (minimize for rate limits)
- Success rate (imports complete without errors)
- User adoption (teams using import tool vs manual)

### Monitoring
- Log API call counts
- Track error rates
- Monitor import durations
- Collect user feedback

## References

- [Jira REST API v3](https://developer.atlassian.com/cloud/jira/platform/rest/v3/)
- [Atlassian API Authentication](https://developer.atlassian.com/cloud/jira/platform/basic-auth-for-rest-apis/)
- [API Token Management](https://id.atlassian.com/manage-profile/security/api-tokens)
