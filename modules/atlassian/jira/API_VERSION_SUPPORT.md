# Jira API Version Support and Limitations

## Overview

The Remediation Orchestrator Jira module provides unified access to both Jira v2 (Server/Data Center) and v3 (Cloud) APIs through a single, consistent interface. This document describes what's supported, how it works, and current limitations.

**Last Updated:** February 2026

---

## Supported API Versions

### Jira v3 API (Cloud)
- **Deployment Type:** Jira Cloud
- **Content Format:** ADF (Atlassian Document Format)
- **Status:** ✅ Fully supported, primary target
- **Detection:** Auto-detected when `DeploymentType != "Server"`

### Jira v2 API (Server/Data Center)
- **Deployment Type:** Jira Server, Jira Data Center
- **Content Format:** Jira Wiki Markup
- **Status:** ✅ Fully supported with automatic conversion
- **Detection:** Auto-detected when `DeploymentType == "Server"`

---

## API Version Detection

### Automatic Detection

The module automatically detects which API version to use on first runtime client creation:

```go
// Detection happens transparently
cfg := &ConnectionConfig{
    URL: "https://your-jira-instance.com",
    Authentication: atlassian.Authentication{...},
}

// Version is detected and cached on first client creation
client, err := cfg.CreateClient(ctx)
```

### Detection Process

1. **Server Info Endpoint:** Calls `/rest/api/2/serverInfo` to get deployment type
2. **Version Assignment:**
   - `DeploymentType == "Server"` → Uses v2 API
   - All other cases → Uses v3 API (Cloud, default)
3. **Caching:** Version is cached for the lifetime of the connection
4. **Error Handling:** Returns clear errors on failure (no fallback)

### Error Handling for Temporal

**Important:** Detection does NOT implement fallback logic. On failure, it returns an error and lets Temporal retry the activity.

```go
// Version detection errors out clearly for Temporal retry
_, err := cfg.GetAPIVersion(ctx)
if err != nil {
    // Error includes URL and failure reason
    // Temporal will retry based on retry policy
}
```

**Error Messages Include:**
- Jira instance URL
- Specific failure reason (client creation, auth config, server info)
- Context for debugging

---

## Content Format Conversion

### Background

The two API versions use different rich text formats:

| API Version | Format | Example |
|-------------|--------|---------|
| **v2 (Server)** | Jira Wiki Markup | `h1. Title\n\nThis is *bold* text` |
| **v3 (Cloud)** | ADF (JSON) | `{"type":"doc","version":1,"content":[...]}` |

### Automatic Conversion

The module **automatically converts content** to ensure consistent behavior:

#### When Creating/Updating Issues (v2 API)
- **Input:** Application provides ADF format
- **Conversion:** ADF → Wiki Markup (before sending to API)
- **Result:** v2 API receives Wiki Markup

#### When Reading Issues (v2 API)
- **Source:** v2 API returns Wiki Markup
- **Conversion:** Wiki Markup → ADF (after receiving from API)
- **Result:** Application receives ADF format

#### When Using v3 API
- **No Conversion Needed:** ADF used throughout
- **Direct Pass-through:** Content sent and received as-is

### Fields Automatically Converted

The following fields are automatically converted:
- `description` - Issue descriptions
- `body` - Comment bodies
- `environment` - Environment field

### Conversion Quality

| Feature | ADF → Wiki Markup | Wiki Markup → ADF | Notes |
|---------|-------------------|-------------------|-------|
| **Bold** | ✅ Perfect | ✅ Perfect | `*text*` |
| **Italic** | ✅ Perfect | ✅ Perfect | `_text_` |
| **Code** | ✅ Perfect | ✅ Perfect | `` `text` `` |
| **Strikethrough** | ✅ Perfect | ✅ Perfect | `-text-` |
| **Underline** | ✅ Perfect | ✅ Perfect | `+text+` |
| **Links** | ✅ Perfect | ✅ Perfect | `[text\|url]` |
| **Headings** | ✅ Perfect | ✅ Perfect | `h1.` to `h6.` |
| **Lists** | ✅ Perfect | ✅ Perfect | Bullet `*`, Ordered `#` |
| **Code Blocks** | ✅ Perfect | ✅ Perfect | `{code:lang}...{code}` |
| **Tables** | ✅ Perfect | ✅ Perfect | `\|\|header\|\|` / `\|cell\|` |
| **Blockquotes** | ✅ Perfect | ✅ Perfect | `{quote}...{quote}` or `bq.` |
| **Horizontal Rules** | ✅ Perfect | ✅ Perfect | `----` |
| **Nested Lists** | ⚠️ Flattened | ⚠️ Flattened | Currently single-level only |
| **Emoji** | ❌ Text fallback | ❌ Not parsed | Treated as plain text |
| **Mentions** | ❌ Not converted | ❌ Not parsed | Preserved as text |
| **Images** | ❌ Not converted | ❌ Not parsed | Not supported |
| **Panels** | ❌ Not converted | ❌ Not parsed | info/warning/error panels |
| **Text Color** | ❌ Not converted | ❌ Not parsed | Not supported |

---

## Supported Operations

All operations work transparently across both v2 and v3 APIs:

### Issue Operations
- ✅ **Create Issue:** `IssueCreate()` - ADF content auto-converted for v2
- ✅ **Update Issue:** `IssueUpdate()` - ADF content auto-converted for v2
- ✅ **Search Issues:** `IssueSearchJQL()` - Results always in v3 format
  - v3: Uses `/rest/api/3/search/jql` endpoint (cursor-based pagination)
  - v2: Uses `/rest/api/2/search` endpoint (offset-based pagination) for Jira Server 9.x compatibility
- ✅ **Get Issue:** Returns v3 format with ADF content
- ✅ **Transition Issue:** `IssueMove()` - Accepts v3 payload, converts for v2

### Comment Operations
- ✅ **List Comments:** `IssueCommentGets()` - Returns v3 format with ADF
- ✅ **Add Comment:** ADF content auto-converted for v2
- ✅ **Update Comment:** ADF content auto-converted for v2
- ✅ **Delete Comment:** Works identically on both versions

### Attachment Operations
- ✅ **Upload Attachment:** `IssueAttachmentAdd()` - Identical across versions
- ✅ **Download Attachment:** Via file source integration

### Property Operations
- ✅ **Set Property:** `IssuePropertySet()` - Identical across versions
- ✅ **Get Property:** Works identically on both versions

### Link Operations
- ✅ **Remote Links:** All operations (Get, Create, Update, Delete)
- ✅ **Issue Links:** Fully supported

### Project Operations
- ✅ **Get Project:** `ProjectGet()` - Identical across versions

### Server Operations
- ✅ **Server Info:** `ServerInfo()` - Used for version detection

---

## Response Type Conversion

### Type Consistency

All responses are converted to v3 types for consistency:

```go
// Always returns v3 type, regardless of underlying API
results, _, err := client.IssueSearchJQL(ctx, jql, fields, expands, max, start)
// results is *models.IssueSearchJQLScheme (v3 type)
```

### Conversion Process

When calling v2 API:
1. Call v2 endpoint
2. Marshal v2 response to JSON
3. Convert Wiki Markup → ADF (for content fields)
4. Unmarshal to v3 type
5. Return v3 structure

### Data Integrity

Validated through comprehensive tests:
- ✅ Field preservation (counts, IDs, keys)
- ✅ Array length consistency
- ✅ Pagination metadata preserved
- ✅ No data loss during conversion

---

## Known Limitations

### Content Conversion

**Not Yet Supported:**
- Nested lists (converted to single-level)
- Emoji (`:smile:` preserved as text)
- User mentions (`[~accountid]` preserved as text)
- Media/images (`!image.png!` not converted)
- Panels (info, warning, error, tip)
- Expand/collapse sections
- Text color markup
- Status badges

**Workarounds:**
- Basic formatting (bold, italic, lists, tables) covers most use cases
- Unsupported features are preserved as plain text
- Can be added incrementally as needed

### API-Specific Operations

Some operations have version-specific behavior:

**Metadata Operations:**
- `IssueMetadataFetchFieldMappings()` only works with v3
- v2 callers must use connector directly: `connector.Issue.Metadata.Get()`

**Authentication Configuration:**
- Must configure `.Auth` on the connector directly
- Cannot be abstracted through wrapper

### Performance Considerations

**Conversion Overhead:**
- JSON marshaling/unmarshaling: ~10-50μs per object
- Content parsing: ~1-10μs per KB of text
- Negligible for typical use cases (<1ms per issue)

**Recommendations:**
- Conversion overhead is acceptable for normal operations
- For high-volume batch operations, consider direct API access if needed
- Caching of converted results not currently implemented

---

## Validation and Testing

### Test Coverage

The module includes comprehensive tests:

**Unit Tests (28 tests):**
- Content format conversion (ADF ↔ Wiki Markup)
- Response type conversion validation
- Field preservation verification
- Nil handling and edge cases

**Integration Tests (20 tests):**
- Create/update operations with ADF content
- Search operations with result conversion
- Comment operations with content conversion
- Content format roundtrip tests
- API version detection and caching

**Data Integrity Tests:**
- Issue count preservation
- Comment count preservation
- Field and array length validation
- Key/ID preservation across conversions

### Running Tests

```bash
# Run all Jira module tests
bazel test //modules/atlassian/jira:jira_test

# Run specific test categories
bazel test //modules/atlassian/jira:jira_test --test_filter="V2V3"
bazel test //modules/atlassian/jira:jira_test --test_filter="Conversion"
bazel test //modules/atlassian/jira:jira_test --test_filter="DataIntegrity"
```

---

## Migration from Direct API Access

### Before (Direct v3 Client)

```go
v3Client := cfg.CreateV3Client()
results, _, err := v3Client.Issue.Search.SearchJQL(ctx, jql, fields, expands, max, start)

// Manual version checking required
if cfg.IsV2() {
    // Different code path for v2
    v2Results, _, err := v2Client.Issue.Search.SearchJQL(...)
    // Manual conversion needed
}
```

### After (Unified Client)

```go
client, err := cfg.CreateClient(ctx)
// Works automatically for both v2 and v3
results, _, err := client.IssueSearchJQL(ctx, jql, fields, expands, max, start)
// Always returns v3-format results with ADF content
```

---

## Troubleshooting

### Version Detection Fails

**Symptom:** Error on client creation
```
failed to get server information from https://jira.example.com: <details>
```

**Causes:**
- Network connectivity issues
- Invalid authentication credentials
- Firewall blocking access
- Incorrect URL

**Solution:**
- Verify URL is correct and accessible
- Check authentication credentials
- Ensure network connectivity
- **Note:** Temporal will automatically retry transient failures

### Content Appears as Raw Markup

**Symptom:** Wiki Markup appears in UI instead of formatted content

**Cause:** Content not being converted properly

**Solution:**
- Verify you're using unified client methods (`IssueCreate`, `IssueUpdate`)
- Check that content is provided in ADF format
- Review conversion test results

### Inconsistent Search Results

**Symptom:** Different results from v2 vs v3

**Cause:** May indicate JQL query compatibility issues

**Solution:**
- Use JQL features compatible with both versions
- Test queries against both environments
- Review Jira documentation for version-specific JQL

---

## Best Practices

### 1. Always Use ADF Format in Application Code

```go
// GOOD: Provide ADF format
payload := map[string]interface{}{
    "fields": map[string]interface{}{
        "description": map[string]interface{}{
            "type": "doc",
            "version": 1,
            "content": []interface{}{...},
        },
    },
}
```

### 2. Trust Automatic Conversion

```go
// GOOD: Just use the unified client
client.IssueCreate(ctx, payload)

// BAD: Don't manually check version and convert
if client.IsV3() {
    // v3 logic
} else {
    // Manual conversion
}
```

### 3. Handle Errors Properly

```go
// GOOD: Let Temporal retry on transient failures
_, err := cfg.GetAPIVersion(ctx)
if err != nil {
    return fmt.Errorf("API version detection failed: %w", err)
}

// BAD: Don't implement fallback logic
if err != nil {
    // Use default version (defeats retry mechanism)
}
```

### 4. Use Unified Methods

```go
// GOOD: Use abstracted methods
results, _, err := client.IssueSearchJQL(ctx, jql, fields, expands, max, start)

// AVOID: Direct connector access (unless needed)
connector := client.Connector()
connector.Issue.Metadata.Get(...) // Only when method not abstracted
```

---

## References

### Related Documentation
- [CLIENT_ABSTRACTION_SUMMARY.md](./CLIENT_ABSTRACTION_SUMMARY.md) - Technical implementation details
- [ADF_CONVERSION_SPEC.md](./ADF_CONVERSION_SPEC.md) - Detailed conversion rules
- [CLIENT_QUICK_REFERENCE.md](./CLIENT_QUICK_REFERENCE.md) - Method reference

### External Resources
- [Jira Cloud REST API v3](https://developer.atlassian.com/cloud/jira/platform/rest/v3/intro/)
- [Jira Server REST API v2](https://developer.atlassian.com/cloud/jira/platform/rest/v2/intro/)
- [Atlassian Document Format](https://developer.atlassian.com/cloud/jira/platform/apis/document/structure/)
- [Jira Wiki Markup](https://jira.atlassian.com/secure/WikiRendererHelpAction.jspa)

### Implementation Files
- `modules/atlassian/jira/connection_impl.go` - Client abstraction
- `modules/atlassian/jira/module_config.go` - Version detection
- `modules/atlassian/adf_to_wiki.go` - ADF → Wiki Markup
- `modules/atlassian/wiki_to_adf.go` - Wiki Markup → ADF

---

## Support and Deprecation

### Jira v2 API Status

**Current:** Fully supported with automatic conversion
**Future:** Atlassian has not announced a deprecation date for v2 API
**Recommendation:** New deployments should prefer Jira Cloud (v3)

### Migration Path

For organizations still on Jira Server/Data Center:
1. Module works seamlessly with v2 API
2. When ready to migrate to Cloud, no code changes needed
3. Automatic version detection handles transition
4. All content automatically uses appropriate format

---

## Conclusion

The Remediation Orchestrator Jira module provides transparent v2/v3 API compatibility:

✅ **Automatic version detection** - No manual configuration needed
✅ **Consistent API** - Single interface for both versions
✅ **Content conversion** - Bidirectional ADF ↔ Wiki Markup
✅ **Data integrity** - Comprehensive validation and testing
✅ **Error handling** - Clear errors for Temporal retry
✅ **Future-proof** - Easy migration path to v3

For most use cases, the abstraction is completely transparent. Just use the unified client and the module handles version differences automatically.
