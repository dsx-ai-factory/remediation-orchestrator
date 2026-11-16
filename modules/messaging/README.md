# messaging

<!-- module-catalog:start -->

> **Prerequisites and limitations** — [Module catalog](../../docs/docs/reference/module-catalog.md)
>
> **`messaging`: Documented setup.** Message formatting helpers do not provision a transport or notification service.
> Prerequisites: Pass formatted messages to a separately configured integration such as HTTP or Slack.
>
> Setup guidance does not establish QA validation or production support.

<!-- module-catalog:end -->

The messaging module provides a common language for describing changes to a message or work item. The central type is `Revision` — a single, typed change to some part of a message, modelled after a multi-part MIME request.

## Revision structure

A `Revision` has two parts:

- **headers** — flat key/value metadata about the change (who, when, which field, etc.)
- **content** — one or more typed representations of the change, keyed by MIME content-type

This mirrors how HTTP multipart works: headers describe the message; content carries the data in whatever formats are useful to the receiver.

```go
rev := messaging.Field("summary",
    messaging.SetContent(messaging.FormatText, "GPU failure on node-42"),
    messaging.SetContent(messaging.FormatHTML, "<b>GPU failure</b> on node-42"),
    messaging.Timestamp(time.Now()),
)
```

The receiver picks whichever content type it can handle:

```go
if v, ok := rev.Content(messaging.FormatHTML); ok {
    // use HTML
} else if v, ok := rev.Content(messaging.FormatText); ok {
    // fall back to plain text
}
```

## Element types

The `ELEMENT` header identifies what part of a message is being changed:

| Constant | Value | Meaning |
|----------|-------|---------|
| `ElementField` | `"field"` | A named field on the message |
| `ElementMessage` | `"message"` | The message body itself |
| `ElementComment` | `"comment"` | A comment attached to the message |
| `ElementAttachment` | `"attachment"` | A file attachment |
| `ElementLink` | `"link"` | An external link |
| `ElementMention` | `"mention"` | A user mention |
| `ElementStatus` | `"status"` | Status of the work item |
| `ElementAssignment` | `"assignment"` | Assignee of the work item |
| `ElementTags` | `"tags"` | Tags or labels |
| `ElementMetadata` | `"metadata"` | Arbitrary module-specific metadata |

Per-element constructors set the element header automatically:

## Standard headers

| Constant | Key | Purpose |
|----------|-----|---------|
| `HeaderElement` | `"ELEMENT"` | What is being changed |
| `HeaderKey` | `"KEY"` | Field name or identifier |
| `HeaderDescription` | `"DESCRIPTION"` | Human-readable description of the change |
| `HeaderTimestamp` | `"TIMESTAMP"` | When the change occurred |
| `HeaderRemove` | `"REMOVE"` | Marks the revision as a removal |

Modules may add their own headers using `SetHeader` with arbitrary keys.

## Content types

Standard content-type constants:

| Constant | Value |
|----------|-------|
| `FormatText` | `text/plain` |
| `FormatHTML` | `text/html` |
| `FormatJSON` | `application/json` |
| `FormatToken` | `text/x-token` |
| `FormatTokenList` | `text/x-token-list` |
| `FormatEmail` | `text/x-email` |
| `FormatURL` | `text/uri-list` |
| `FormatFile` | `application/vnd.maestro.fileref+json` |
| `FormatNumber` | `text/x-number` |
| `FormatBoolean` | `text/x-boolean` |

Module-specific types extend this with vendor subtypes (e.g. `application/vnd.atlassian.adf+json`).

### Wildcard lookup

`Content` supports a `/*` suffix to match any subtype under a top-level type:

```go
// matches "text/plain", "text/html", etc.
v, ok := rev.Content("text/*")
```

## Removals

A revision with no content entries, or with `REMOVE: true` in its headers, signals a removal:

```go
rev := messaging.Field("assignee", messaging.Remove())
rev.IsRemoval() // true
```

## Go API

### Constructors

Per-element constructors (each sets the appropriate `ELEMENT` header):

```go
messaging.Message(opts...)            // element = "message"
messaging.Comment(opts...)            // element = "comment"
messaging.Attachment(opts...)         // element = "attachment"
messaging.Link(opts...)               // element = "link"
messaging.Mention(opts...)            // element = "mention"
messaging.Status(opts...)             // element = "status"
messaging.Assignment(opts...)         // element = "assignment"
messaging.Tags(opts...)               // element = "tags"
messaging.Field(name string, opts...)    // element = "field", KEY = name
messaging.Metadata(name string, opts...) // element = "metadata", KEY = name
```

Examples:

```go
rev := messaging.Field("priority",
    messaging.SetContent(messaging.FormatText, "High"),
)

rev := messaging.Status(
    messaging.SetContent(messaging.FormatText, "In Progress"),
)

rev := messaging.Comment(
    messaging.SetContent(messaging.FormatText, "Rebooting node."),
    messaging.Timestamp(time.Now()),
)

// Low-level: build a revision directly with options
rev := messaging.NewRevision(
    messaging.SetHeader(messaging.HeaderElement, messaging.ElementField),
    messaging.SetHeaderParam(messaging.HeaderElement, "name", "priority"),
    messaging.SetContent(messaging.FormatText, "High"),
)
```

### Reading a revision

```go
// Element type
el := rev.Element() // e.g. "field"

// Typed header read — Header assigns into the provided pointer and returns true on success
var key string
if rev.Header(messaging.HeaderKey, &key) {
    fmt.Println("field:", key)
}

// Convenience accessor for KEY header
if key, ok := rev.Key(); ok {
    fmt.Println("field:", key)
}

// Content by type
if v, ok := rev.Content(messaging.FormatText); ok {
    fmt.Println("text:", v)
}

// Iterate all content types in deterministic order
for ct := range rev.ContentTypes() {
    v, _ := rev.Content(ct)
    fmt.Println(ct, v)
}

// Check for removal
if rev.IsRemoval() {
    // field should be cleared
}
```

## Starlark API

Scripts interact with the messaging module through element-specific functions, `messaging.field`, and `messaging.revision`.

### Per-element functions

Each element type has a dedicated constructor with signature `(value, headers={})`:

```python
messaging.field("summary", "GPU failure on node-42")           # field with name
messaging.message("GPU failure on node-42")                    # body/message
messaging.comment("Rebooting node.")                           # comment
messaging.status("In Progress")                                # status
messaging.assignment("user@example.com")                       # assignment
messaging.tags(["gpu", "critical"])                            # tags (list → text/x-token-list)
messaging.attachment(file_data)                                # attachment
messaging.link("https://runbook.example.com")                  # link
messaging.mention("user@example.com")                          # mention
messaging.metadata("some-key", value)                          # metadata
```

The `value` argument is type-switched:

- `string` → `text/plain`
- `list of strings` → `text/x-token-list`
- `number` → `text/x-number`
- `dict of content-type → value` → explicit multi-format
- anything else → `application/json`

### `messaging.field(name, value, headers={})`

Creates a `field` revision. Identical to the per-element functions but includes `name` as the `KEY` header:

```python
# string -> text/plain
messaging.field("summary", "GPU failure on node-42")

# list of strings -> text/x-token-list
messaging.field("labels", ["gpu", "critical"])

# dict of content-type -> value (explicit multi-format)
messaging.field("description", {
    "text/plain": "GPU failure on node-42",
    "text/html":  "<b>GPU failure</b> on node-42",
})

# extra headers via headers=
messaging.field("comment", "Rebooting.", headers = {"jira.jsd_public": True})
```

### `messaging.revision(headers={}, content={})`

Lower-level constructor for arbitrary revisions. Defaults the `ELEMENT` header to `"message"` if omitted.

```python
messaging.revision(
    headers = {"ELEMENT": messaging.elements.STATUS},
    content  = {messaging.format.TEXT: "In Progress"},
)
```

### `messaging.format`

Constants for common content types:

```python
messaging.format.TEXT       # "text/plain"
messaging.format.HTML       # "text/html"
messaging.format.JSON       # "application/json"
messaging.format.URL        # "text/uri-list"
messaging.format.FILE       # "application/vnd.maestro.fileref+json"
messaging.format.EMAIL      # "text/x-email"
messaging.format.TOKEN       # "text/x-token"
messaging.format.TOKEN_LIST  # "text/x-token-list"
messaging.format.BOOLEAN    # "text/x-boolean"
messaging.format.NUMBER     # "text/x-number"
```

### `messaging.elements`

Constants for element types:

```python
messaging.elements.FIELD       # "field"
messaging.elements.MESSAGE     # "message"
messaging.elements.COMMENT     # "comment"
messaging.elements.ATTACHMENT  # "attachment"
messaging.elements.LINK        # "link"
messaging.elements.STATUS      # "status"
messaging.elements.ASSIGNMENT  # "assignment"
messaging.elements.TAGS        # "tags"
messaging.elements.MENTION     # "mention"
messaging.elements.METADATA    # "metadata"
```

### Reading revision attributes in scripts

```python
revisions = workitem.read(fields = ["comment", "status"])

for rev in revisions:
    print(rev.element)          # e.g. "comment"
    print(rev.headers["KEY"])   # field name if present
    print(rev.content)          # dict of content-type -> value
```
