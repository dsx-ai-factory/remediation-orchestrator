# ADF ↔ Jira Markup Conversion Specification

## Overview

This document specifies the conversion rules between:
- **ADF (Atlassian Document Format)**: JSON-based rich text format used by Jira v3 API
- **Jira Wiki Markup**: Text-based markup format used by Jira v2 API (NOT standard Markdown!)

**Important:** Jira v2 uses **Wiki Markup**, not Markdown. While similar to Markdown, there are key differences:
- Links: `[text|url]` (pipe) not `[text](url)` (parentheses)
- Ordered lists: `#` not `1.`
- Code blocks: `{code}...{code}` or `{noformat}...{noformat}` not ` ``` `
- Tables: `||header||` and `|cell|` not Markdown tables

## Implementation Status

✅ **ADF → Wiki Markup** is implemented in `modules/atlassian/adf_to_wiki.go`

Supported conversions:
- Text formatting: bold (`*`), italic (`_`), code (` {{ }} `), strikethrough (`-`), underline (`+`)
- Text color: `{color:X}...{color}`
- Links: `[text|url]`
- Headings: `h1.` through `h6.`
- Lists: bullet (`*`) and ordered (`#`)
- Code blocks: `{code:lang}` or `{noformat}`
- Blockquotes: `{quote}...{quote}`
- Panels: `{info}`, `{note}`, `{warning}`, `{tip}`, `{panel}`
- Tables: `||header||` and `|cell|`
- Horizontal rules: `----`
- Superscript/subscript: `^` and `~`
- Inline cards: converted to links
- Expand/collapse: `{expand:title}...{expand}`

✅ **Wiki Markup → ADF** is implemented in `modules/atlassian/wiki_to_adf.go`

Supported conversions:
- Text formatting: bold (`*`), italic (`_`), code (`{{ }}`), strikethrough (`-`), underline (`+`)
- Text color: `{color:X}...{color}`
- Superscript/subscript: `^` and `~`
- Links: named `[text|url]` and bare URL `[http://...]`
- Headings: `h1.` through `h6.`
- Lists: bullet (`*`, `-`), ordered (`#`), nested (`**`, `##`), mixed (`#*`, `*#`)
- Code blocks: `{code:lang}...{code}` and `{noformat}...{noformat}`
- Blockquotes: `{quote}...{quote}` and `bq.`
- Panels: `{info}`, `{note}`, `{warning}`, `{tip}`, `{panel}`
- Tables: `||header||` and `|cell|`
- Horizontal rules: `----`, `____`, `****`
- Escape characters: `\*`, `\_`, `\{`, etc.
- Line breaks: `\\`

Not yet supported in Wiki Markup → ADF:
- Citations: `??text??`
- Mentions: `[~username]` / `@username`
- Images: `!image.png!`
- Expand/collapse: `{expand}...{expand}`
- Emoticons

## Conversion Principles

1. **Best-effort conversion**: Convert what is possible, gracefully degrade what isn't
2. **Preserve semantics**: Maintain meaning over exact formatting
3. **Round-trip safety**: ADF → Markup → ADF should preserve supported features
4. **No data loss warnings**: Log when features are dropped during conversion

---

## Text Formatting (Marks)

### Bold Text

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"text","text":"bold","marks":[{"type":"strong"}]}` | `*bold*` | Use single asterisk (Jira standard) |
| **Markup → ADF** | `*bold*` | `{"type":"text","text":"bold","marks":[{"type":"strong"}]}` | Word-boundary aware: `file*name*here` stays literal |

**Edge Cases:**
- Nested bold within other formatting: Preserve both marks in ADF, combine in markup
- Empty bold: `*` → Keep as literal asterisk
- Unclosed bold: `*text` → Treat as literal asterisk

---

### Italic Text

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"text","text":"italic","marks":[{"type":"em"}]}` | `_italic_` | Use underscore (Jira standard) |
| **Markup → ADF** | `_italic_` | `{"type":"text","text":"italic","marks":[{"type":"em"}]}` | Word-boundary aware |

**Edge Cases:**
- Overlapping bold/italic: `_*text*_` → Both marks in ADF
- Italic with underscores in text: `_hello_world_` → Parse carefully
- Unclosed italic: `_text` → Treat as literal underscore

---

### Strikethrough

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"text","text":"strike","marks":[{"type":"strike"}]}` | `-strike-` | Use hyphens (Jira v2 format) |
| **Markup → ADF** | `-strike-` | `{"type":"text","text":"strike","marks":[{"type":"strike"}]}` | Word-boundary aware: `compute-node-example` stays literal |

**Edge Cases:**
- Single hyphen: `-` → Treat as literal
- Hyphens in text: `-some-text-` → Must have word boundaries

---

### Inline Code

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"text","text":"code","marks":[{"type":"code"}]}` | `{{code}}` | Use Jira double-brace format |
| **Markup → ADF** | `{{code}}` | `{"type":"text","text":"code","marks":[{"type":"code"}]}` | Jira wiki markup format |

**Edge Cases:**
- Single braces: `{text}` → Not treated as code (requires double braces)
- Unclosed: `{{text` → Treated as literal

---

### Links

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"text","text":"link","marks":[{"type":"link","attrs":{"href":"http://example.com"}}]}` | `[link|http://example.com]` | Use Jira pipe format |
| **Markup → ADF** | `[link|url]` or `[http://url]` | `{"type":"text","text":"link","marks":[{"type":"link","attrs":{"href":"url"}}]}` | Named links and bare URL links supported |

**Edge Cases:**
- Bare URL link: `[http://example.com]` → Link with URL as both text and href
- Bare mailto: `[mailto:user@example.com]` → Mailto link
- Brackets without URL scheme: `[not a link]` → Treated as literal text
- Link with special chars: Passed through as-is in ADF attrs

---

### Underline

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"text","text":"under","marks":[{"type":"underline"}]}` | `+under+` | Use Jira plus format |
| **Markup → ADF** | `+under+` | `{"type":"text","text":"under","marks":[{"type":"underline"}]}` | Jira-specific |

**Edge Cases:**
- Not standard markdown - may not round-trip perfectly
- Single plus: `+` → Treat as literal

---

### Text Color

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"text","text":"colored","marks":[{"type":"textColor","attrs":{"color":"#ff0000"}}]}` | `{color:#ff0000}colored{color}` | Jira color macro |
| **Markup → ADF** | `{color:#ff0000}text{color}` | `{"type":"text","text":"text","marks":[{"type":"textColor","attrs":{"color":"#ff0000"}}]}` | Parse Jira macro |

**Edge Cases:**
- Named colors: `{color:red}` → Passed through as-is (no hex mapping)
- Nested markup inside color: `{color:#ccc}*bold*{color}` → Both textColor and strong marks
- Unclosed color macro → Treated as literal text

---

### Combined Marks

**Example:**
```json
{
  "type": "text",
  "text": "bold italic",
  "marks": [
    {"type": "strong"},
    {"type": "em"}
  ]
}
```
↔ `_*bold italic*_`

**Rules:**
- Apply marks inside-out: italic, then bold
- Preserve all compatible marks
- Drop incompatible combinations gracefully

---

## Block Nodes

### Paragraphs

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"paragraph","content":[...]}` | Text content + `\n\n` | Double newline separates paragraphs |
| **Markup → ADF** | Text with `\n\n` | `{"type":"paragraph","content":[...]}` | Split on double newlines |

**Edge Cases:**
- Empty paragraph: Keep as empty paragraph node in ADF, omit in markup
- Leading/trailing whitespace: Preserve in ADF, normalize in markup
- Single newline: Treat as hard break, not paragraph break

---

### Headings

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"heading","attrs":{"level":1},"content":[...]}` | `h1. Title` | Use Jira heading syntax |
| **Markup → ADF** | `h1. Title` | `{"type":"heading","attrs":{"level":1},"content":[...]}` | Jira wiki format only (not Markdown `#`) |

**Levels:** `h1.` through `h6.` -- inline marks are parsed within heading content

**Edge Cases:**
- Heading without content: Keep heading node with empty content
- Heading level > 6: Clamp to level 6
- Inline formatting in headings: Preserve marks

---

### Lists

#### Unordered Lists

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"bulletList","content":[{"type":"listItem","content":[...]}]}` | `* Item 1\n* Item 2` | Use asterisk (Jira standard) |
| **Markup → ADF** | `* Item` or `- Item` | `{"type":"bulletList","content":[{"type":"listItem","content":[...]}]}` | Both `*` and `-` markers supported |

#### Ordered Lists

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"orderedList","content":[{"type":"listItem","content":[...]}]}` | `# Item 1\n# Item 2` | Use `#` (Jira standard) |
| **Markup → ADF** | `# Item` | `{"type":"orderedList","content":[{"type":"listItem","content":[...]}]}` | Jira wiki format (not Markdown `1.`) |

**Nesting:**
```
ADF:
{
  "type": "bulletList",
  "content": [
    {
      "type": "listItem",
      "content": [
        {"type": "paragraph", "content": [...]},
        {"type": "bulletList", "content": [...]}  // nested
      ]
    }
  ]
}

Markup:
* Item 1
** Nested item
** Another nested
* Item 2
```

**Nesting:** Fully supported. `**` creates nested bullet lists, `##` nested ordered lists, `#*` and `*#` create mixed nested lists. Sub-list type is determined by the last marker character.

**Edge Cases:**
- Empty list items: Keep in ADF, render as `* ` in markup
- Mixed nested lists: `#* item` creates ordered list with nested bullet sub-list
- Depth jumps (e.g. `*` then `***`): Treated as single nesting level

---

### Code Blocks

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"codeBlock","attrs":{"language":"java"},"content":[{"type":"text","text":"code"}]}` | `{code:java}\ncode\n{code}` | Use Jira code macro |
| **Markup → ADF** | `{code:java}code{code}` | `{"type":"codeBlock","attrs":{"language":"java"},"content":[...]}` | Jira wiki format only |

**Languages:** Passed through as-is (no mapping). `{noformat}` also supported, rendered as codeBlock without language.

**Edge Cases:**
- Code block without language: Omit language attr in ADF, no specifier in markup
- Empty code block: Keep node in ADF, render as `{code}{code}` in markup
- Code with triple backticks inside: Use Jira macro format

---

### Blockquotes

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"blockquote","content":[...]}` | `{quote}...{quote}` | Use Jira quote macro |
| **Markup → ADF** | `bq. Text` or `{quote}...{quote}` | `{"type":"blockquote","content":[...]}` | Both single-line and multi-line forms |

**Edge Cases:**
- Multi-line quotes: `{quote}` block collects all lines until closing `{quote}`
- Inner content: Parsed as paragraphs (split on blank lines)
- `bq.` only supports single-line content

---

### Horizontal Rule

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"rule"}` | `----` | Use four hyphens (Jira standard) |
| **Markup → ADF** | `----` or `____` or `****` | `{"type":"rule"}` | Four or more characters, must fill entire line |

**Edge Cases:**
- Must be on its own line with no other text
- Three-character variants (`---`) are not recognized (Jira wiki requires four)

---

## Special Nodes

### Hard Break

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"hardBreak"}` | `\n` | Newline in markup output |
| **Markup → ADF** | `\\` or literal newline in paragraph | `{"type":"hardBreak"}` | Both forms produce hardBreak nodes |

---

### Emoji

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"emoji","attrs":{"shortName":":smile:",...}}` | (not converted) | Not yet implemented |
| **Markup → ADF** | `:smile:` or emoticons like `:)` | N/A | Not yet implemented |

**Status:** Not supported in either direction. Would require an emoji shortName-to-ID mapping table.

---

### Mentions

| Direction | Input | Output | Notes |
|-----------|-------|--------|-------|
| **ADF → Markup** | `{"type":"mention","attrs":{"id":"557058:user-id","text":"@John Doe"}}` | (not converted) | Not yet implemented in adf_to_wiki.go |
| **Markup → ADF** | `[~accountid:id]` or `[~username]` or `@username` | N/A | Not yet implemented in wiki_to_adf.go |

**Status:** Not supported in either direction. Mention nodes are recognized as inline but silently dropped.

---

## V3-Only Nodes (Lossy Conversion)

### Tables

**ADF Structure:**
```json
{
  "type": "table",
  "content": [
    {
      "type": "tableRow",
      "content": [
        {"type": "tableHeader", "content": [...]},
        {"type": "tableHeader", "content": [...]}
      ]
    },
    {
      "type": "tableRow",
      "content": [
        {"type": "tableCell", "content": [...]},
        {"type": "tableCell", "content": [...]}
      ]
    }
  ]
}
```

**Conversion to Markup:**
```
|| Header 1 || Header 2 ||
| Cell 1 | Cell 2 |
| Cell 3 | Cell 4 |
```

**Conversion from Markup:**
Parse Jira table syntax → Create table node

**Edge Cases:**
- Nested tables: Flatten or render as text
- Empty cells: Preserve structure
- Cell alignment: Not supported in v2 markup, drop
- Merged cells: Not supported, split

---

### Panels

**ADF:**
```json
{
  "type": "panel",
  "attrs": {"panelType": "info"},
  "content": [...]
}
```

**Markup:**
```
{info}
Panel content here
{info}
```

**Panel Types (bidirectional):**
- `info` ↔ `{info}...{info}` or `{panel}...{panel}`
- `note` ↔ `{note}...{note}`
- `warning` ↔ `{warning}...{warning}`
- `error` → `{error}...{error}` (ADF → Markup only)
- `success` ↔ `{tip}...{tip}`

**Markup → ADF:** Inner content is parsed as paragraphs. `{panel:title=T}` is supported but the title parameter is not preserved in ADF (ADF panel has no title attr).

---

### Expand/Collapse

**ADF:**
```json
{
  "type": "expand",
  "attrs": {"title": "Click to expand"},
  "content": [...]
}
```

**Markup:**
```
{expand:Click to expand}
Content here
{expand}
```

**Fallback:** Flatten content with heading: `h6. Click to expand\nContent`

---

### Status Badges

**ADF:**
```json
{
  "type": "status",
  "attrs": {
    "text": "In Progress",
    "color": "blue",
    "localId": "status-id"
  }
}
```

**Markup Conversion:**
- Option 1: Plain text in parentheses: `(In Progress)`
- Option 2: Colored text: `{color:blue}In Progress{color}`
- Option 3: Drop entirely, just keep text

---

### Date

**ADF:**
```json
{
  "type": "date",
  "attrs": {
    "timestamp": "1640995200000"
  }
}
```

**Markup Conversion:**
Format as ISO date string or relative: `2022-01-01` or `{date:2022-01-01}`

---

### Media (Images/Files)

**Markup → ADF: Not supported.** The `!image.png!` wiki syntax cannot be converted to ADF at parse time because ADF `media` nodes require a media-services UUID (`attrs.id`), not a filename. Resolving filenames to UUIDs requires API calls to Jira (attachment lookup, upload, mime type detection) which is outside the scope of the pure text-to-structure parser in `wiki_to_adf.go`. The ADF → Markup direction works because the write pipeline resolves UUIDs to URLs before `adf_to_wiki.go` renders them.

**ADF:**
```json
{
  "type": "mediaSingle",
  "content": [
    {
      "type": "media",
      "attrs": {
        "type": "file",
        "id": "61cf9262-1634-4023-9a60-310e69cf669b",
        "mimeType": "image/gif",
        "collection": "",
        "height": 1,
        "width": 1
      }
    }
  ]
}
```

**Markup — images** (`mimeType` starts with `image/` or `attrs.type == "image"`):
```
!https://jira.example.com/secure/attachment/49375/download.gif!
```

**Markup — file attachments** (all other media):
```
[https://jira.example.com/secure/attachment/49375/report.pdf|https://jira.example.com/secure/attachment/49375/report.pdf]
```

**How `attrs.id` is resolved for v2 targets:**

In Jira Cloud (v3) the `id` is an Atlassian media-services UUID, not a URL. When writing a comment to a v2 (Server/DC) instance the write pipeline:
1. Uploads the attachment to the v2 instance, obtaining its content URL.
2. Calls `ActivityMediaID` on the source content URL to get the media UUID (v3 only; returns nil for v2).
3. Rewrites `attrs.id` to the uploaded attachment's content URL.
4. Stamps the attachment's `mimeType` onto `attrs.mimeType`.
5. `ADFToWikiMarkup` then renders the node as `!url!` or `[url|url]` based on `mimeType`.

**Notes:**
- `mimeType` is NOT present in the raw ADF from Jira Cloud (`attrs.type` is always `"file"` for uploaded files). It is injected by the write pipeline at step 4 above.
- Video/audio: no native Wiki Markup equivalent; rendered as `[url|url]`.

---

### Inline Cards

**ADF:**
```json
{
  "type": "inlineCard",
  "attrs": {
    "url": "http://example.com"
  }
}
```

**Markup Conversion:**
Render as link: `[http://example.com]`

---

## Unsupported/Lossy Conversions

### Text Alignment
**ADF:** Mark with `alignment` attribute
**Markup:** Not supported → Drop alignment, keep text

### Background Color
**ADF:** `backgroundColor` mark
**Markup:** Not supported → Drop, keep text

### Subscript/Superscript
**ADF:** `subsup` mark with `type: "sub"` or `"sup"`
**Markup:** Use `~subscript~` and `^superscript^` (Jira-specific)
**Status:** Supported in both directions

---

## Conversion Algorithm Outline

### ADF → Markup

```
function convertADFToMarkup(adfDoc):
    if adfDoc.type == "doc":
        return convertContent(adfDoc.content)
    
function convertContent(nodes):
    result = ""
    for node in nodes:
        result += convertNode(node)
    return result

function convertNode(node):
    switch node.type:
        case "paragraph":
            return convertInline(node.content) + "\n\n"
        case "heading":
            level = node.attrs.level
            prefix = "h" + level + ". "
            return prefix + convertInline(node.content) + "\n\n"
        case "bulletList":
            return convertList(node.content, "*")
        case "orderedList":
            return convertList(node.content, "#")
        case "codeBlock":
            lang = node.attrs.language || ""
            code = extractText(node.content)
            return "{code:" + lang + "}\n" + code + "\n{code}\n\n"
        case "blockquote":
            return "bq. " + convertInline(node.content) + "\n\n"
        case "rule":
            return "----\n\n"
        case "panel":
            return convertPanel(node)
        case "table":
            return convertTable(node)
        case "expand":
            return convertExpand(node)
        // ... more cases
        default:
            log("Unsupported node type: " + node.type)
            return convertContent(node.content)

function convertInline(nodes):
    result = ""
    for node in nodes:
        if node.type == "text":
            result += applyMarks(node.text, node.marks)
        else if node.type == "hardBreak":
            result += "\\\\"
        else if node.type == "emoji":
            result += node.attrs.shortName
        else if node.type == "mention":
            result += "[~accountid:" + node.attrs.id + "]"
        // ... more inline types
    return result

function applyMarks(text, marks):
    if !marks or marks.empty:
        return text
    
    // Apply marks inside-out
    for mark in marks.reverse():
        switch mark.type:
            case "strong":
                text = "*" + text + "*"
            case "em":
                text = "_" + text + "_"
            case "code":
                text = "`" + text + "`"
            case "strike":
                text = "-" + text + "-"
            case "underline":
                text = "+" + text + "+"
            case "link":
                text = "[" + text + "|" + mark.attrs.href + "]"
            case "textColor":
                text = "{color:" + mark.attrs.color + "}" + text + "{color}"
            // ... more marks
    return text
```

### Markup → ADF

```
function convertMarkupToADF(markup):
    doc = {
        "version": 1,
        "type": "doc",
        "content": []
    }
    
    // Split into blocks (paragraphs, headings, lists, etc.)
    blocks = parseBlocks(markup)
    
    for block in blocks:
        node = convertBlockToADF(block)
        if node:
            doc.content.push(node)
    
    return doc

function parseBlocks(text):
    // State machine parser
    // Recognize:
    // - Headings: h1. ... or # ...
    // - Lists: *, #, -
    // - Code blocks: {code}...{code} or ```...```
    // - Blockquotes: bq. ... or > ...
    // - Panels: {info}...{info}
    // - Tables: ||...|| or |...|
    // - HR: ----, ****, ____
    // - Paragraphs: everything else
    
function convertBlockToADF(block):
    switch block.type:
        case "heading":
            return {
                "type": "heading",
                "attrs": {"level": block.level},
                "content": parseInline(block.text)
            }
        case "paragraph":
            return {
                "type": "paragraph",
                "content": parseInline(block.text)
            }
        case "bulletList":
            return {
                "type": "bulletList",
                "content": block.items.map(item => ({
                    "type": "listItem",
                    "content": [{"type": "paragraph", "content": parseInline(item)}]
                }))
            }
        // ... more blocks

function parseInline(text):
    nodes = []
    pos = 0
    
    while pos < text.length:
        // Look for inline markers: *, _, `, -, [, :, {color}, etc.
        match = findNextMarker(text, pos)
        
        if match:
            // Add plain text before marker
            if match.start > pos:
                nodes.push(createTextNode(text.substring(pos, match.start)))
            
            // Parse marked text
            markedNode = parseMarkedText(match)
            nodes.push(markedNode)
            
            pos = match.end
        else:
            // No more markers, add remaining text
            nodes.push(createTextNode(text.substring(pos)))
            break
    
    return nodes

function parseMarkedText(match):
    marks = []
    
    // Determine mark types from delimiters
    if match.delimiter == "*":
        marks.push({"type": "strong"})
    else if match.delimiter == "_":
        marks.push({"type": "em"})
    // ... more mark types
    
    // Recursively parse inner content for nested marks
    innerContent = parseInline(match.innerText)
    
    // Apply marks to all text nodes
    return applyMarksToNodes(innerContent, marks)
```

---

## Implementation Notes

### Error Handling
- Invalid ADF structure: Skip malformed nodes, log warning
- Unclosed markup delimiters: Treat as literal text
- Unknown node/mark types: Log and skip, preserve text content

### Performance Considerations
- Cache parsed results for frequently accessed content
- Use streaming parser for large documents
- Limit recursion depth for nested structures

### Testing Strategy
- Unit tests for each conversion rule
- Round-trip tests: ADF → Markup → ADF
- Edge case test suite
- Real-world content samples from Jira instances

### Version Compatibility
- Track which ADF features are used in which Jira versions
- Provide version-specific converters if needed
- Default to most compatible format

---

## Usage Examples

### Example 1: Simple Text with Formatting

**ADF Input:**
```json
{
  "version": 1,
  "type": "doc",
  "content": [
    {
      "type": "paragraph",
      "content": [
        {"type": "text", "text": "Hello "},
        {"type": "text", "text": "world", "marks": [{"type": "strong"}]},
        {"type": "text", "text": "!"}
      ]
    }
  ]
}
```

**Markup Output:**
```
Hello *world*!
```

---

### Example 2: Complex Document

**Markup Input:**
```
h1. Project Overview

This is a *bold* statement with _italic_ text.

bq. Important quote here

* List item 1
* List item 2
** Nested item

{code:java}
public class Example {
    // code here
}
{code}

See [Jira|https://jira.atlassian.com] for more.
```

**ADF Output:**
```json
{
  "version": 1,
  "type": "doc",
  "content": [
    {
      "type": "heading",
      "attrs": {"level": 1},
      "content": [{"type": "text", "text": "Project Overview"}]
    },
    {
      "type": "paragraph",
      "content": [
        {"type": "text", "text": "This is a "},
        {"type": "text", "text": "bold", "marks": [{"type": "strong"}]},
        {"type": "text", "text": " statement with "},
        {"type": "text", "text": "italic", "marks": [{"type": "em"}]},
        {"type": "text", "text": " text."}
      ]
    },
    {
      "type": "blockquote",
      "content": [
        {
          "type": "paragraph",
          "content": [{"type": "text", "text": "Important quote here"}]
        }
      ]
    },
    {
      "type": "bulletList",
      "content": [
        {
          "type": "listItem",
          "content": [
            {
              "type": "paragraph",
              "content": [{"type": "text", "text": "List item 1"}]
            }
          ]
        },
        {
          "type": "listItem",
          "content": [
            {
              "type": "paragraph",
              "content": [{"type": "text", "text": "List item 2"}]
            },
            {
              "type": "bulletList",
              "content": [
                {
                  "type": "listItem",
                  "content": [
                    {
                      "type": "paragraph",
                      "content": [{"type": "text", "text": "Nested item"}]
                    }
                  ]
                }
              ]
            }
          ]
        }
      ]
    },
    {
      "type": "codeBlock",
      "attrs": {"language": "java"},
      "content": [
        {
          "type": "text",
          "text": "public class Example {\n    // code here\n}"
        }
      ]
    },
    {
      "type": "paragraph",
      "content": [
        {"type": "text", "text": "See "},
        {
          "type": "text",
          "text": "Jira",
          "marks": [
            {
              "type": "link",
              "attrs": {"href": "https://jira.atlassian.com"}
            }
          ]
        },
        {"type": "text", "text": " for more."}
      ]
    }
  ]
}
```

---

## Implementation Status

### ✅ COMPLETED

**1. ADF → Wiki Markup Converter**
- **Location:** `modules/atlassian/adf_to_wiki.go`
- **Function:** `ADFToWikiMarkup(doc map[string]any) (string, error)`
- **Tests:** `modules/atlassian/adf_to_wiki_test.go`
- **Status:** Fully implemented and tested

**2. Wiki Markup → ADF Converter** 
- **Location:** `modules/atlassian/wiki_to_adf.go`
- **Function:** `WikiMarkupToADF(markup string) (map[string]any, error)`
- **Tests:** `modules/atlassian/wiki_to_adf_test.go`
- **Status:** ✅ Implemented in Phase 1

**Coverage:**
- ✅ Text formatting: bold (`*`), italic (`_`), code (` {{ }} `), strikethrough (`-`), underline (`+`)
- ✅ Superscript (`^`) and subscript (`~`)
- ✅ Links (`[text|url]`)
- ✅ Headings (`h1.` through `h6.`)
- ✅ Paragraphs (double newline separated)
- ✅ Bullet lists (`*` or `-`)
- ✅ Ordered lists (`#`)
- ✅ Code blocks (`{code:lang}...{code}` and `{noformat}...{noformat}`)
- ✅ Blockquotes (`{quote}...{quote}` and `bq.`)
- ✅ Tables (`||header||` and `|cell|`)
- ✅ Horizontal rules (`----`)

**Not Yet Implemented:**
- ❌ Nested lists (currently flattened)
- ❌ Emoji (`:emoji:` → text)
- ❌ Mentions (`[~accountid:id]`)
- ❌ Status badges
- ❌ Date nodes

**Implemented:**
- ✅ Panels (`{info}`, `{warning}`, `{tip}`, etc.) — `success` maps to `{tip}`
- ✅ Text color (`{color:#hex}text{color}`)
- ✅ Expand/collapse (`{expand:title}...{expand}`)

**3. Client Integration**
- **Location:** `modules/atlassian/jira/client.go`
- **Function:** `convertTextContent(value interface{}, toADF bool) interface{}`
- **Status:** ✅ Helper function implemented, ready for use

**Usage Notes:**
- Conversion helper is available but NOT automatically applied yet
- Callers can explicitly convert if needed
- Future: Can auto-apply in comment/issue operations

## Implementation Status & Next Steps

### Already Implemented ✅

**Location:** `modules/atlassian/adf_to_wiki.go`

**Function:** `ADFToWikiMarkup(doc map[string]any) (string, error)`

**Coverage:**
- All basic text marks (bold, italic, code, strike, underline, link)
- All heading levels (h1-h6)
- Lists (bullet and ordered)
- Code blocks with language
- Blockquotes
- Tables (with headers and cells)
- Horizontal rules
- Superscript/subscript
- Hard breaks
- Inline cards → links

**Gaps in existing implementation:**
- No emoji support (`:smile:` → text)
- No mention support (`[~accountid:id]`)
- No date support
- No expand/collapse support
- No status badge support

### Still Needed ❌

1. **Wiki Markup → ADF Parser (NEW)**
   - **Location:** `modules/atlassian/wiki_to_adf.go`
   - **Function:** `WikiMarkupToADF(markup string) (map[string]any, error)`
   - **Priority:** HIGH - Required for v2 client to write to v3 API
   - **Complexity:** MEDIUM - Need to build a parser for Wiki Markup syntax

2. **Enhance existing ADF → Wiki converter**
   - Add emoji support
   - Add mention support
   - Add media/image support
   - Add panel support
   - Add expand support
   - **Priority:** MEDIUM - Nice to have for completeness

3. **Integration into Client methods**
   - **Location:** `modules/atlassian/jira/client.go`
   - Auto-detect field types that need conversion
   - Apply conversion in:
     - Comment body fields (create/update)
     - Issue description field (create/update)
     - Custom text area fields
   - **Priority:** HIGH - Required for transparent v2/v3 compatibility

4. **Comprehensive tests**
   - Unit tests for Wiki → ADF parser
   - Round-trip tests: ADF → Wiki → ADF
   - Integration tests with real Jira content
   - **Priority:** HIGH - Ensure correctness

### Recommended Implementation Order

**Phase 1: Basic Wiki → ADF (Minimum Viable)**
1. Implement Wiki Markup parser for:
   - Text formatting (bold, italic, code, strike, underline)
   - Links
   - Headings
   - Paragraphs
2. Add to `wiki_to_adf.go`
3. Write unit tests

**Phase 2: Lists and Blocks**
1. Add support for:
   - Bullet lists
   - Ordered lists
   - Code blocks
   - Blockquotes
2. Write tests

**Phase 3: Tables**
1. Add table parsing
2. Handle complex table cases (nested content)
3. Write tests

**Phase 4: Integration**
1. Create conversion utilities in Client:
   ```go
   // ConvertFieldValue converts between v2 and v3 formats for text fields
   func (c *Client) ConvertFieldValue(fieldType string, value interface{}, toV3 bool) (interface{}, error)
   ```
2. Auto-detect and convert in:
   - `IssueCommentGets` (v2 → v3)
   - Comment create/update (v3 → v2 when needed)
   - Issue fields with ADF/markup
3. Add integration tests

**Phase 5: Enhancement (Optional)**
1. Add emoji, mentions, media support to both directions
2. Add panel, expand, status support
3. Add text color support
4. Performance optimization (caching, lazy conversion)

### Integration Points

The Client will need to convert in these scenarios:

**Scenario 1: v2 Client reading v3 data**
```go
// When v2 client calls IssueCommentGets or GetWorkItem
// v3 API returns ADF → Convert to Wiki Markup
result := v3Client.Issue.Comment.Gets(...)
for _, comment := range result.Comments {
    comment.Body = ConvertADFToWikiMarkup(comment.Body)
}
```

**Scenario 2: v2 Client writing to v3 API** (Currently blocked!)
```go
// When v2 client creates/updates comment with Wiki Markup
// Need to convert Wiki Markup → ADF before sending to v3 API
payload := {
    body: WikiMarkupToADF(wikiMarkupString)
}
v3Client.Issue.Comment.Add(payload)
```

**Scenario 3: v3 Client reading v2 data**
```go
// When v3 client calls v2 API
// v2 API returns Wiki Markup → Convert to ADF
result := v2Client.Issue.Comment.Gets(...)
for _, comment := range result.Comments {
    comment.Body = WikiMarkupToADF(comment.Body)
}
```

**Scenario 4: v3 Client writing to v2 API**
```go
// When v3 client updates with ADF
// Need to convert ADF → Wiki Markup before sending to v2 API
payload := {
    body: ConvertADFToWikiMarkup(payload.body)
}
v2Client.Issue.Comment.Add(payload)
```

### Detection Strategy

To automatically convert, we need to detect field types:

```go
func needsConversion(fieldKey string) bool {
    // Fields that use ADF in v3 but Wiki Markup in v2
    textFieldTypes := []string{
        "description",    // Issue description
        "comment",        // Comment body
        "environment",    // Environment field
        // Add custom text area fields
    }
    return slices.Contains(textFieldTypes, fieldKey)
}

func isADF(value interface{}) bool {
    // Detect if value is ADF format (has "type": "doc", "version": 1)
    if m, ok := value.(map[string]interface{}); ok {
        return m["type"] == "doc" && m["version"] != nil
    }
    return false
}

func isWikiMarkup(value interface{}) bool {
    // Wiki markup is plain string
    _, ok := value.(string)
    return ok
}
```

### Files to Create/Modify

**New Files:**
1. `modules/atlassian/wiki_to_adf.go` - Parser implementation
2. `modules/atlassian/wiki_to_adf_test.go` - Tests

**Modified Files:**
1. `modules/atlassian/adf_to_wiki.go` - Enhancements (emoji, mentions, etc.)
2. `modules/atlassian/adf_to_wiki_test.go` - Additional tests
3. `modules/atlassian/jira/client.go` - Add conversion logic
4. `modules/atlassian/jira/BUILD.bazel` - Update dependencies

### Open Questions

1. **When to convert?**
   - Option A: Always auto-convert transparently
   - Option B: Provide both raw and converted versions
   - Option C: Require explicit conversion calls
   - **Recommendation:** Option A for simplicity

2. **How to handle conversion errors?**
   - Option A: Return error (strict)
   - Option B: Return original + log warning (permissive)
   - Option C: Return best-effort conversion (lossy)
   - **Recommendation:** Option C with detailed logging

3. **Performance concerns?**
   - Should we cache converted values?
   - Should conversion be lazy (on-demand)?
   - **Recommendation:** Start simple, optimize if needed

4. **Which fields need conversion?**
   - Only known system fields (description, comment)?
   - All text area custom fields?
   - **Recommendation:** Start with known fields, add configuration for custom fields
