# Jira Simulator

An in-process Jira REST API v3 simulator for testing Jira integrations.

## Overview

This simulator provides a semantically correct implementation of the Jira REST API v3 for use in integration tests. It supports creating, reading, updating, and deleting issues, along with comments, attachments, properties, remote links, and changelog tracking.

## Features

- **In-memory storage** - No persistence, resets on restart
- **Permissive authentication** - Accepts any credentials
- **Semantic correctness** - Validates fields, enforces workflows, tracks changes
- **Static configuration** - Projects, issue types, fields, and workflows from embedded JSON
- **JQL search** - Simple JQL parser supporting common queries
- **ManagedSimulator interface** - Integrates with existing test framework
- **Workflow enforcement** - Only allows valid status transitions
- **Changelog tracking** - Records all field changes
- **Multiple connections** - Run isolated simulators with different data sets

## Supported Endpoints

### Issues
- `POST /rest/api/3/issue` - Create issue
- `GET /rest/api/3/issue/{issueIdOrKey}` - Get issue (supports expansions and `update` operations)
- `PUT /rest/api/3/issue/{issueIdOrKey}` - Update issue
- `DELETE /rest/api/3/issue/{issueIdOrKey}` - Delete issue

#### Issue Update Operations

The `PUT /rest/api/3/issue/{issueIdOrKey}` endpoint supports both direct field updates via `fields` and granular operations via `update`:

**Supported Operations:**
- **`set`**: Set a field value (works for arrays and scalars)
- **`add`**: Add a value to an array field  
- **`remove`**: Remove a value from an array field (fails silently if not found)
- **`edit`**: Edit an item (only supported for comments)

**Query Parameters:**
- **`returnIssue`** (boolean, default: false): When `true`, returns the updated issue in the response (200 OK) instead of 204 No Content

**Example:**
```json
PUT /rest/api/3/issue/TEST-1?returnIssue=true

{
  "fields": {
    "description": "Direct field update"
  },
  "update": {
    "summary": [{"set": "New summary"}],
    "labels": [
      {"add": "urgent"},
      {"remove": "low-priority"}
    ],
    "comment": [
      {"edit": {"id": "10001", "body": "Updated text"}}
    ]
  }
}
```

**Response:**
- With `returnIssue=true`: Returns 200 OK with the full issue object
- Without `returnIssue` (default): Returns 204 No Content with empty body

**Rules:**
- Each field should appear in either `fields` OR `update`, not both
- `fields` are processed first, then `update` operations
- Array fields support: `set`, `add`, `remove`
- Scalar fields support: `set`
- Comments support: `edit`

#### Issue Expansions

The GET issue endpoint supports the following expansions via the `expand` query parameter:

- **`renderedFields`** - Field values wrapped in `<span>` tags for HTML rendering
- **`names`** - Map of field key to display name for all fields in the system
- **`schema`** - Map of field key to schema definition for all fields
- **`editmeta`** - Edit metadata (field requirements, allowed values, etc.)
- **`transitions`** - Available workflow transitions from current state
- **`changelog`** - Full change history for the issue

**Examples:**
```
GET /rest/api/3/issue/TEST-1?expand=renderedFields
GET /rest/api/3/issue/TEST-1?expand=names,schema
GET /rest/api/3/issue/TEST-1?expand=editmeta,transitions
```

Multiple expansions can be requested by separating them with commas. Unknown expansions are silently ignored.

#### Comment Field Structure

When retrieving an issue, the `comment` field is returned as a paginated `CommentPage` structure:

```json
{
  "id": "10001",
  "key": "TEST-1",
  "fields": {
    "comment": {
      "comments": [
        {
          "id": "10000",
          "body": {...},
          "author": {...},
          "created": "2026-01-27T12:00:00.000+0000",
          "updated": "2026-01-27T12:00:00.000+0000"
        }
      ],
      "maxResults": 1,
      "total": 1,
      "startAt": 0
    },
    "summary": "Issue with comments"
  }
}
```

This structure includes:
- **`comments`**: Array of comment objects
- **`maxResults`**: Total number of comments in this response
- **`total`**: Total number of comments available
- **`startAt`**: Starting position in the overall result set (always 0 in the simulator)

#### Component Field Structure

When retrieving an issue, the `components` field is automatically expanded from component IDs to full component objects:

**Input (when creating/updating):**
```json
{
  "fields": {
    "components": [
      {"id": "10732"},
      {"id": "10729"}
    ]
  }
}
```

**Output (when retrieving):**
```json
{
  "fields": {
    "components": [
      {
        "self": "http://localhost/rest/api/3/component/10732",
        "id": "10732",
        "name": "Disk",
        "description": "HDD/SSD related issues"
      },
      {
        "self": "http://localhost/rest/api/3/component/10729",
        "id": "10729",
        "name": "GPU",
        "description": "GPU problems"
      }
    ]
  }
}
```

Components are defined per-project in the project JSON files under `static/{connection}/projects/{PROJECT_KEY}.json`.

### Projects
- `GET /rest/api/3/project/{projectKeyOrID}` - Get project details

### Fields
- `GET /rest/api/3/field` - Get all field definitions

### Create Metadata
- `GET /rest/api/3/issue/createmeta/{projectIdOrKey}/issuetypes/{issueTypeId}` - Get create metadata

### Transitions
- `GET /rest/api/3/issue/{issueIdOrKey}/transitions` - Get available transitions
- `POST /rest/api/3/issue/{issueIdOrKey}/transitions` - Perform transition

### Comments
- `GET /rest/api/3/issue/{issueIdOrKey}/comment` - Get all comments (supports pagination)
  - Query parameters:
    - `startAt` (integer, default: 0): The index of the first item to return
    - `maxResults` (integer, default: 50): The maximum number of items to return per page
    - `expand` (string): Comma-separated list of fields to expand (e.g., `renderedBody,properties`)
- `POST /rest/api/3/issue/{issueIdOrKey}/comment` - Add comment
- `GET /rest/api/3/issue/{issueIdOrKey}/comment/{commentId}` - Get specific comment
- `PUT /rest/api/3/issue/{issueIdOrKey}/comment/{commentId}` - Update comment
- `DELETE /rest/api/3/issue/{issueIdOrKey}/comment/{commentId}` - Delete comment

### Attachments
- `POST /rest/api/3/issue/{issueIdOrKey}/attachments` - Upload attachments (assigns a media UUID to each file)
- `GET /rest/api/3/attachment/{attachmentId}` - Get attachment metadata
- `DELETE /rest/api/3/attachment/{attachmentId}` - Delete attachment

### Media Services (Atlassian media API simulation)
- `HEAD /secure/attachment/{id}/{filename}` - Returns `307 Temporary Redirect` to `/file/{mediaUUID}/binary`. Used by `ActivityMediaID` to discover the media UUID for an uploaded attachment.
- `GET /file/{mediaUUID}/binary` - Serves the raw attachment bytes with the correct `Content-Type`.

### Properties
- `GET /rest/api/3/issue/{issueIdOrKey}/properties` - Get all properties
- `GET /rest/api/3/issue/{issueIdOrKey}/properties/{propertyKey}` - Get property
- `PUT /rest/api/3/issue/{issueIdOrKey}/properties/{propertyKey}` - Set property
- `DELETE /rest/api/3/issue/{issueIdOrKey}/properties/{propertyKey}` - Delete property

### Remote Links
- `GET /rest/api/3/issue/{issueIdOrKey}/remotelink` - Get all remote links
- `POST /rest/api/3/issue/{issueIdOrKey}/remotelink` - Create remote link
- `GET /rest/api/3/issue/{issueIdOrKey}/remotelink/{linkId}` - Get remote link
- `PUT /rest/api/3/issue/{issueIdOrKey}/remotelink/{linkId}` - Update remote link
- `DELETE /rest/api/3/issue/{issueIdOrKey}/remotelink/{linkId}` - Delete remote link

### Changelog
- `GET /rest/api/3/issue/{issueIdOrKey}/changelog` - Get issue changelog

### Search
- `POST /rest/api/3/search/jql` - JQL search (new format, also supports GET)
- `GET /rest/api/3/search/jql` - JQL search (new format)
- `POST /rest/api/3/search` - JQL search (deprecated, kept for compatibility)
- `GET /rest/api/3/search` - JQL search (deprecated, kept for compatibility)

### Server Info
- `GET /rest/api/3/serverInfo` - Get server information

### Jira Expressions
- `POST /rest/api/3/expression/evaluate` - Evaluate Jira expressions (limited support)

#### Expression Evaluation

The simulator provides limited support for Jira expression evaluation, specifically for filtering issue properties by update time.

**Supported use case:**
- Filter properties updated since a given timestamp

**Request format:**
```json
{
  "expression": "<any string, ignored>",
  "context": {
    "issue": {
      "key": "TEST-1"
    },
    "custom": {
      "lastSyncedAt": {
        "type": "json",
        "value": "2024-01-01T12:00:00Z"
      }
    }
  }
}
```

**Response format:**
```json
{
  "value": {
    "properties": [
      {
        "key": "propertyKey",
        "updated": "2024-01-15T14:30:00.000+0000",
        "value": "property value"
      }
    ]
  },
  "meta": {
    "complexity": { ... }
  }
}
```

**Behavior:**
- Returns properties where `updated > lastSyncedAt`
- If `lastSyncedAt` value is `null`, uses current time (returns empty list)
- If issue doesn't exist, returns empty properties list
- Expression string is ignored (not evaluated)

## Usage

### In Integration Tests

```go
import "github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim"

func TestMyJiraIntegration(t *testing.T) {
    // Create simulator
    sim, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
    if err != nil {
        t.Fatalf("Failed to create simulator: %v", err)
    }
    
    // Start simulator - automatically cleaned up when test ends
    address, err := sim.Start(t)
    if err != nil {
        t.Fatalf("Failed to start simulator: %v", err)
    }
    
    // Use address in your test
    // e.g., "http://127.0.0.1:12345"
    
    // Get module config for Remediation Orchestrator
    moduleName, config, err := sim.GetModuleConfigSnippet(address)
    // Returns: "jira", TOML config string
}
```

<a id="with-maestro-integration-framework"></a>

### With Remediation Orchestrator Integration Framework

```go
env := NewTestEnvironment(t,
    WithSimulator("jira", sim),
    // ... other config
)
```

## Connections

The simulator supports multiple isolated connections, each with its own static data (projects, fields, workflows). This allows you to run multiple Jira simulators simultaneously for testing different scenarios.

### Available Connections

- **`ConnectionTest`** (`"test"`) - Default connection with TEST and DEMO projects

### Creating Multiple Simulators

```go
// Create two independent simulators
sim1, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)
sim2, err := jirasim.NewJiraSimulator(jirasim.ConnectionTest)

// Each has its own HTTP server and isolated data
address1, _ := sim1.Start(t)
address2, _ := sim2.Start(t)

// Data in sim1 is completely independent of sim2
// Changes in one don't affect the other
```

### Connection Data Organization

Static data is organized by connection name:

```
static/
  test/
    fields/
      fields.json         # Field definitions
    projects/
      TEST.json           # TEST project configuration
      DEMO.json           # DEMO project configuration
    issuetypes/
      bug.json            # Bug workflow transitions
      task.json           # Task workflow transitions
      story.json          # Story workflow transitions
      epic.json           # Epic workflow transitions
      subtask.json        # Sub-task workflow transitions
```

### Adding New Connections

Every connection other than `test` is a directory of fixture files that a package embeds and registers with `jirasim.RegisterConnection` from its `init()` function. Tests that use the connection blank-import that package. See [Adding New Connections](CONNECTIONS.md#adding-new-connections) for the steps, including importing the fixture files from a real Jira server with the [`jirasim-import` tool](cmd/jirasim-import/README.md).

## Static Configuration

### Projects
- **TEST** (ID: 10000) - Test project
- **DEMO** (ID: 10001) - Demo project

### Issue Types (both projects)
1. **Bug** (ID: 1) - Bug tracking
2. **Task** (ID: 2) - Task management
3. **Story** (ID: 3) - User stories
4. **Epic** (ID: 4) - Large initiatives
5. **Sub-task** (ID: 5) - Subtasks

### Workflows

Each issue type has a workflow with the following states:
- **Bug**: Open → In Progress → In Review → Resolved → Closed (with Reopened)
- **Task/Story/Epic/Sub-task**: To Do → In Progress → Done

### Fields

30+ standard fields including:
- `summary`, `description`, `status`, `priority`
- `assignee`, `reporter`, `creator`
- `created`, `updated`, `resolutiondate`
- `labels`, `components`, `fixVersions`, `versions`
- `comment`, `attachment`, `environment`, `duedate`

Plus 10 custom fields:
- `customfield_10001` - Story Points (number)
- `customfield_10002` - Epic Link (string)
- `customfield_10003` - Sprint (array)
- `customfield_10004` - Test Case ID (string)
- `customfield_10005` - Severity (select)
- `customfield_10006` - Impact (multi-select)
- `customfield_10007` - Root Cause (textarea)
- `customfield_10008` - Target Date (date)
- `customfield_10009` - Customer Name (string)
- `customfield_10010` - Business Value (number)

## JQL Support

The simulator includes a simple JQL parser supporting:
- **Equality**: `field = value`, `field != value`
- **Contains**: `field ~ value`, `field !~ value`
- **IN operator**: `field IN (val1, val2, val3)`
- **NOT IN operator**: `field NOT IN (val1, val2)`
- **IS/IS NOT**: `field IS EMPTY`, `field IS NOT NULL`
- **AND operator**: `condition1 AND condition2`
- **CHANGED operator**: Query changelog for field changes
  - `field CHANGED` - Field was modified at any time
  - `field CHANGED FROM "oldValue"` - Field changed from a specific value
  - `field CHANGED TO "newValue"` - Field changed to a specific value
  - `field CHANGED FROM "oldValue" TO "newValue"` - Field changed from/to specific values
  - `field CHANGED BY user` - Field changed by a specific user

### Field Aliases

The simulator supports both legacy "issue" terminology and new "work item" terminology for field names:

- **Issue Key**: `key`, `issuekey`, `issue`, `workitem`, `workitemkey`
- **Issue ID**: `id`, `issueid`
- **Issue Type**: `type`, `issuetype`, `worktype`

This ensures compatibility with both old and new Jira JQL queries.

### CHANGED Operator Notes

The CHANGED operator queries the issue changelog to find issues where specific fields have been modified. It supports:

- Simple change detection: `status CHANGED`
- Value-specific changes: `status CHANGED FROM "Open" TO "Closed"`
- User-specific changes: `assignee CHANGED BY jsmith`
- Partial matching: `status CHANGED TO "Closed"` (matches any change that resulted in "Closed")

The CHANGED operator works with any field that is tracked in the changelog. In real Jira, not all fields support CHANGED (e.g., attachment, comment fields), but the simulator allows CHANGED on any field that has changelog entries.

Reference: [JQL Operators Documentation](https://support.atlassian.com/jira-service-management-cloud/docs/jql-operators/)

Example JQL queries:
```
project = TEST
project = TEST AND status = Open
summary ~ bug
status IN (Open, In Progress, Resolved)
issue = TEST-1234
workitem = TEST-1234
key = TEST-1234
status CHANGED
status CHANGED FROM "Open" TO "Closed"
assignee CHANGED BY jsmith
priority CHANGED
```

### Search Endpoint Differences

**New `/rest/api/3/search/jql` endpoint:**
- Uses `nextPageToken` for pagination
- Response includes `isLast` boolean field
- Response format:
```json
{
  "isLast": true,
  "issues": [...],
  "nextPageToken": "50"  // Only present if more results available
}
```

**Deprecated `/rest/api/3/search` endpoint:**
- Uses `startAt` and `maxResults` for pagination
- Response includes pagination metadata
- Response format:
```json
{
  "startAt": 0,
  "maxResults": 50,
  "total": 100,
  "issues": [...]
}
```

## V2 API Compatibility

The simulator exposes both v3 (Jira Cloud) and v2 (Jira Server/DC) endpoints on the same HTTP server. Responses are transparently converted when the client uses a v2 path (`/rest/api/2/...`).

### ADF → Wiki Markup conversion

When a v2 client fetches an issue or comment, the simulator converts any ADF fields (description, comment body) to Jira Wiki Markup before responding. This is handled by `convertResponseForV2` / `convertMapForV2` in `simulator.go`.

### Media ID resolution for v2

ADF `media` nodes store Atlassian media-services UUIDs in `attrs.id`. Jira Server/DC has no media services — attachments are referenced by their content URL instead. Before converting ADF to Wiki Markup for v2 responses, `resolveMediaIDsForV2` traverses the ADF in-place and replaces each media UUID with the corresponding attachment content URL (looked up via `attachmentByMediaID`).

After resolution the `media` node is rendered:
- As `!content-url!` if the attachment MIME type is an image.
- As `[content-url|content-url]` for all other file types.

### Media UUID lifecycle

1. `POST /rest/api/3/issue/{key}/attachments` — the simulator generates a UUID v4 for each uploaded file and stores it in `attachmentByMediaID`.
2. `HEAD /secure/attachment/{id}/{filename}` — redirects to `/file/{uuid}/binary`, letting the `ActivityMediaID` workflow activity discover the UUID.
3. `GET /file/{uuid}/binary` — serves the file bytes.
4. v2 GET responses — `resolveMediaIDsForV2` replaces UUIDs with content URLs so Wiki Markup renders correct links.

## Architecture

```
jirasim/
├── simulator.go        # Main simulator with ManagedSimulator interface
├── handlers.go         # HTTP endpoint handlers
├── static_data.go      # Embedded static data loader
├── field_source.go     # JQL field source implementation
├── jql/               
│   ├── parser.go       # Simple JQL parser
│   └── parser_test.go  # JQL parser tests
└── static/
    ├── fields.json     # Field definitions
    ├── projects/
    │   ├── TEST.json   # Test project
    │   └── DEMO.json   # Demo project
    └── workflows/
        ├── bug.json    # Bug workflow
        ├── task.json   # Task workflow
        ├── story.json  # Story workflow
        ├── epic.json   # Epic workflow
        └── subtask.json # Subtask workflow
```

## Customization

To add more projects, issue types, or workflows:
1. Create new JSON files in `static/projects/` or `static/workflows/`
2. Add `//go:embed` directives in `static_data.go`
3. Update `loadStaticData()` to load the new files

To add more fields:
- Edit `static/fields.json` and add field definitions

## Limitations

- OR operator not yet supported in JQL (only AND)
- Complex JQL functions not supported
- No support for issue links (different from remote links)
- No support for watchers or votes
- Basic field validation (doesn't validate all field constraints)
- Workflow transitions are enforced but transition screens are not fully implemented

## Testing

```bash
# Test the simulator
bazel test //integration/sim/jirasim:jirasim_test

# Test the JQL parser
bazel test //integration/sim/jirasim/jql:jql_test
```
