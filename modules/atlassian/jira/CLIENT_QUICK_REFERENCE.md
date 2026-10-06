# Jira Client Quick Reference

## Creating a Client

```go
import "github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian/jira"

// Wrap any v2 or v3 connector
client := jira.NewClient(connector)

// Check version
if client.IsV3() {
    // v3-specific logic
}
```

## Common Operations

### Search for Issues

```go
results, resp, err := client.IssueSearchJQL(
    ctx,
    "project = TEST AND status = Open",  // JQL query
    []string{"summary", "status"},       // fields
    nil,                                 // expand
    50,                                  // maxResults
    "0",                                 // startAt
)
// Returns: *models.IssueSearchJQLScheme (always v3 type)
```

### Get Comments

```go
page, resp, err := client.IssueCommentGets(
    ctx,
    "TEST-123",                          // issue key
    "+created",                          // orderBy
    []string{"renderedBody"},            // expand
    0,                                   // startAt
    10,                                  // maxResults
)
// Returns: *models.IssueCommentPageScheme (always v3 type)
// Comment bodies: ADF for v3 client, Wiki Markup for v2 client
```

### Transition Issue

```go
payload := &models.IssueMoveOptionsV3{
    Fields: &models.IssueScheme{
        // Optional field updates during transition
    },
}

resp, err := client.IssueMove(
    ctx,
    "TEST-123",     // issue key
    "31",           // transition ID
    payload,        // v3 payload (auto-converts to v2 if needed)
)
```

### Add Attachment

```go
file, _ := os.Open("document.pdf")
defer file.Close()

attachments, resp, err := client.IssueAttachmentAdd(
    ctx,
    "TEST-123",       // issue key
    "document.pdf",   // filename
    file,             // io.Reader
)
```

### Set Property

```go
resp, err := client.IssuePropertySet(
    ctx,
    "TEST-123",              // issue key
    "lastSyncedAt",          // property key
    map[string]any{          // property value
        "timestamp": time.Now(),
    },
)
```

### Get Project

```go
project, resp, err := client.ProjectGet(
    ctx,
    "TEST",                  // project key or ID
    []string{"issueTypes"},  // expand
)
```

### Get Server Info

```go
info, resp, err := client.ServerInfo(ctx)
fmt.Println(info.Version, info.BaseURL)
```

## Content Format Conversion

### Automatic Conversion (Always v3 Format)

All Client methods return v3 format - both structure and content:
- **v3 client calling v3 API**: Returns ADF as-is (no conversion)
- **v2 client calling v2 API**: Converts Wiki Markup → ADF automatically

When you call `IssueSearchJQL` or `IssueCommentGets`:
- Comment bodies (`Body`) are always `*CommentNodeScheme` (ADF)
- Issue descriptions are always `*CommentNodeScheme` (ADF)
- No need to check client version or handle multiple formats

**Example:**
```go
// Always returns ADF content, regardless of underlying API
comments, _, _ := client.IssueCommentGets(ctx, "TEST-123", "+created", nil, 0, 10)
for _, comment := range comments.Comments {
    // comment.Body is *CommentNodeScheme (ADF structure)
    // Always the same type, no conversion needed by caller
}
```

### Manual Conversion (When Needed)

```go
import "github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"

// Wiki Markup → ADF
wiki := "This is *bold* and _italic_ text"
adf, err := atlassian.WikiMarkupToADF(wiki)

// ADF → Wiki Markup
adfDoc := map[string]any{
    "type": "doc",
    "version": 1,
    "content": [...],
}
wiki, err := atlassian.ADFToWikiMarkup(adfDoc)
```

## Accessing Underlying Connector

For operations not abstracted by Client:

```go
connector := client.Connector()

// Use for v2-specific operations
if !client.IsV3() {
    v2Client := connector.(*v2.Client)
    result, _, _ := v2Client.Issue.Metadata.Get(ctx, projectKey, false, false)
}

// Use for v3-specific operations
if client.IsV3() {
    v3Client := connector.(*v3.Client)
    // v3-specific calls
}
```

## Working with HTTP Client

```go
httpClient := client.GetHTTPClient()
if httpClient != nil {
    // Customize HTTP behavior
    httpClient.Timeout = 30 * time.Second
}
```

## Custom Requests

```go
// Create custom request
req, err := client.NewRequest(
    ctx,
    http.MethodPost,
    "rest/api/3/issue",
    "application/json",
    payload,
)

// Execute request
var result models.IssueScheme
resp, err := client.Call(req, &result)
```

## Wiki Markup Syntax Quick Reference

| Format | Syntax | Example |
|--------|--------|---------|
| Bold | `*text*` | `*bold*` |
| Italic | `_text_` | `_italic_` |
| Code | `{{text}}` | `{{code}}` |
| Strike | `-text-` | `-strike-` |
| Underline | `+text+` | `+underline+` |
| Link | `[text\|url]` | `[Jira\|https://jira.example.com]` |
| Heading | `h1.` to `h6.` | `h1. Title` |
| Bullet List | `* item` | `* Item 1\n* Item 2` |
| Ordered List | `# item` | `# First\n# Second` |
| Code Block | `{code:lang}..{code}` | `{code:java}\ncode\n{code}` |
| Quote | `{quote}..{quote}` | `{quote}quoted{quote}` |
| Quote (alt) | `bq. text` | `bq. Quote here` |
| Table Header | `\|\|text\|\|` | `\|\|Col1\|\|Col2\|\|` |
| Table Cell | `\|text\|` | `\|Cell1\|Cell2\|` |
| HR | `----` | `----` |
| Superscript | `^text^` | `^super^` |
| Subscript | `~text~` | `~sub~` |

Note: Jira Wiki Markup is NOT standard Markdown! Key differences:
- Links use pipe `[text|url]` not parentheses `[text](url)`
- Ordered lists use `#` not `1.`
- Code blocks use `{code}` not triple backticks

## ADF Structure Quick Reference

```json
{
  "version": 1,
  "type": "doc",
  "content": [
    {
      "type": "paragraph",
      "content": [
        {
          "type": "text",
          "text": "Plain text"
        },
        {
          "type": "text",
          "text": "bold text",
          "marks": [{"type": "strong"}]
        },
        {
          "type": "text",
          "text": "link",
          "marks": [
            {
              "type": "link",
              "attrs": {"href": "http://example.com"}
            }
          ]
        }
      ]
    }
  ]
}
```

## Troubleshooting

### Working with Comment Bodies

```go
// Comment bodies are always *CommentNodeScheme (ADF structure)
for _, comment := range commentsPage.Comments {
    if comment.Body != nil {
        // Access ADF structure directly
        // No type assertion needed - it's always *CommentNodeScheme
        body := comment.Body
        // Access ADF fields: body.Type, body.Content, etc.
    }
}
```

### Conversion Failures

Conversion happens automatically and uses best-effort approach:
- If conversion fails, the original content is preserved
- Errors are silently ignored (no operation failure)
- Most common Wiki Markup features are supported

```go
// Manual conversion with error handling (if needed)
adf, err := atlassian.WikiMarkupToADF(wiki)
if err != nil {
    // Fallback: use original format or return error
    log.Warn("Failed to convert Wiki Markup", "error", err)
}
```

### Missing Features in Conversion

If you encounter content that doesn't convert properly:
1. Check `ADF_CONVERSION_SPEC.md` for supported features
2. Content with unsupported features is preserved as-is
3. Submit feature request for missing converters
4. Most common features (formatting, links, lists, tables) work correctly

## Best Practices

1. **Always use Client methods** instead of direct connector access when available
2. **Check client version** when working with comment/description bodies
3. **Use v3 payload types** - Client handles v2 conversion automatically
4. **Let conversion happen naturally** - Don't force format unless needed
5. **Log conversion errors** - Help identify missing features
6. **Test with both v2 and v3** - Ensure compatibility

## Getting Help

- See `CLIENT_ABSTRACTION_SUMMARY.md` for detailed implementation notes
- See `ADF_CONVERSION_SPEC.md` for conversion rules and edge cases
- Check existing usage in `activities.go` for examples
