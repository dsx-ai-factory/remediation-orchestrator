// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package atlassian

import (
	"encoding/json"
	"testing"
)

func adfTextNodes(t *testing.T, result map[string]any, paraIdx int) []any {
	t.Helper()
	content := result["content"].([]any)
	para := content[paraIdx].(map[string]any)
	return para["content"].([]any)
}

func adfNodeMark(t *testing.T, node any) string {
	t.Helper()
	n := node.(map[string]any)
	marks, ok := n["marks"]
	if !ok {
		return ""
	}
	return marks.([]any)[0].(map[string]any)["type"].(string)
}

func adfNodeHasMark(t *testing.T, node any, markType string) bool {
	t.Helper()
	n := node.(map[string]any)
	marks, ok := n["marks"]
	if !ok {
		return false
	}
	for _, m := range marks.([]any) {
		if m.(map[string]any)["type"] == markType {
			return true
		}
	}
	return false
}

func adfNodeLinkHref(t *testing.T, node any) string {
	t.Helper()
	n := node.(map[string]any)
	marks, ok := n["marks"]
	if !ok {
		return ""
	}
	for _, m := range marks.([]any) {
		mark := m.(map[string]any)
		if mark["type"] == "link" {
			return mark["attrs"].(map[string]any)["href"].(string)
		}
	}
	return ""
}

func adfNodeText(t *testing.T, node any) string {
	t.Helper()
	return node.(map[string]any)["text"].(string)
}

func adfBlockTypes(t *testing.T, result map[string]any) []string {
	t.Helper()
	content := result["content"].([]any)
	types := make([]string, len(content))
	for i, item := range content {
		types[i] = item.(map[string]any)["type"].(string)
	}
	return types
}

func TestWikiMarkupToADF_Empty(t *testing.T) {
	result, err := WikiMarkupToADF("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result["type"] != "doc" {
		t.Errorf("expected type 'doc', got %v", result["type"])
	}
	content := result["content"].([]any)
	if len(content) != 0 {
		t.Errorf("expected empty content, got %d items", len(content))
	}
}

func TestWikiMarkupToADF_SimpleParagraph(t *testing.T) {
	result, err := WikiMarkupToADF("Hello world")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 paragraph, got %d", len(content))
	}
	para := content[0].(map[string]any)
	if para["type"] != "paragraph" {
		t.Errorf("expected paragraph type, got %v", para["type"])
	}
}

// --- Inline marks with word-boundary checks ---

func TestWikiMarkupToADF_BoldText(t *testing.T) {
	result, err := WikiMarkupToADF("This is *bold* text")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 text nodes, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "This is " {
		t.Errorf("expected 'This is ', got %q", adfNodeText(t, nodes[0]))
	}
	if adfNodeText(t, nodes[1]) != "bold" || adfNodeMark(t, nodes[1]) != "strong" {
		t.Errorf("expected bold 'bold', got text=%q mark=%q", adfNodeText(t, nodes[1]), adfNodeMark(t, nodes[1]))
	}
	if adfNodeText(t, nodes[2]) != " text" {
		t.Errorf("expected ' text', got %q", adfNodeText(t, nodes[2]))
	}
}

func TestWikiMarkupToADF_BoldAtStartOfLine(t *testing.T) {
	result, err := WikiMarkupToADF("*Instance details*")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	types := adfBlockTypes(t, result)
	if len(types) != 1 || types[0] != "paragraph" {
		t.Fatalf("expected 1 paragraph, got %v", types)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "Instance details" || adfNodeMark(t, nodes[0]) != "strong" {
		t.Errorf("expected bold 'Instance details', got text=%q mark=%q", adfNodeText(t, nodes[0]), adfNodeMark(t, nodes[0]))
	}
}

func TestWikiMarkupToADF_ItalicText(t *testing.T) {
	result, err := WikiMarkupToADF("This is _italic_ text")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 text nodes, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[1]) != "italic" || adfNodeMark(t, nodes[1]) != "em" {
		t.Errorf("expected italic 'italic', got text=%q mark=%q", adfNodeText(t, nodes[1]), adfNodeMark(t, nodes[1]))
	}
}

func TestWikiMarkupToADF_InlineCode(t *testing.T) {
	result, err := WikiMarkupToADF("Use {{CLOSED}} to close")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 text nodes, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[1]) != "CLOSED" || adfNodeMark(t, nodes[1]) != "code" {
		t.Errorf("expected code 'CLOSED', got text=%q mark=%q", adfNodeText(t, nodes[1]), adfNodeMark(t, nodes[1]))
	}
}

func TestWikiMarkupToADF_StrikethroughText(t *testing.T) {
	result, err := WikiMarkupToADF("This is -struck- text")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 text nodes, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[1]) != "struck" || adfNodeMark(t, nodes[1]) != "strike" {
		t.Errorf("expected strike 'struck', got text=%q mark=%q", adfNodeText(t, nodes[1]), adfNodeMark(t, nodes[1]))
	}
}

func TestWikiMarkupToADF_UnderlineText(t *testing.T) {
	result, err := WikiMarkupToADF("This is +underlined+ text")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 text nodes, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[1]) != "underlined" || adfNodeMark(t, nodes[1]) != "underline" {
		t.Errorf("expected underline 'underlined', got text=%q mark=%q", adfNodeText(t, nodes[1]), adfNodeMark(t, nodes[1]))
	}
}

func TestWikiMarkupToADF_LinkInline(t *testing.T) {
	result, err := WikiMarkupToADF("Visit [Jira|https://jira.atlassian.com] now")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 text nodes, got %d", len(nodes))
	}
	linkNode := nodes[1].(map[string]any)
	if linkNode["text"] != "Jira" {
		t.Errorf("expected link text 'Jira', got %v", linkNode["text"])
	}
	marks := linkNode["marks"].([]any)
	linkMark := marks[0].(map[string]any)
	if linkMark["type"] != "link" {
		t.Errorf("expected link mark, got %v", linkMark["type"])
	}
	attrs := linkMark["attrs"].(map[string]any)
	if attrs["href"] != "https://jira.atlassian.com" {
		t.Errorf("expected href 'https://jira.atlassian.com', got %v", attrs["href"])
	}
}

func TestWikiMarkupToADF_ItalicAttributionWithNestedLink(t *testing.T) {
	result, err := WikiMarkupToADF("_(synced from [DEMO-123|https://jira.example.com/browse/DEMO-123])_")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 text nodes, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "(synced from " || !adfNodeHasMark(t, nodes[0], "em") {
		t.Errorf("expected italic attribution prefix, got text=%q mark=%q", adfNodeText(t, nodes[0]), adfNodeMark(t, nodes[0]))
	}
	if adfNodeText(t, nodes[1]) != "DEMO-123" {
		t.Errorf("expected linked key text, got %q", adfNodeText(t, nodes[1]))
	}
	if !adfNodeHasMark(t, nodes[1], "em") {
		t.Error("expected linked key to retain outer italic mark")
	}
	if got := adfNodeLinkHref(t, nodes[1]); got != "https://jira.example.com/browse/DEMO-123" {
		t.Errorf("expected linked key href, got %q", got)
	}
	if adfNodeText(t, nodes[2]) != ")" || !adfNodeHasMark(t, nodes[2], "em") {
		t.Errorf("expected italic attribution suffix, got text=%q mark=%q", adfNodeText(t, nodes[2]), adfNodeMark(t, nodes[2]))
	}
}

func TestWikiMarkupToADF_PreservesMultiByteText(t *testing.T) {
	const text = "We’ll close it — café"
	result, err := WikiMarkupToADF(text)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if got := adfNodeText(t, nodes[0]); got != text {
		t.Errorf("expected %q, got %q", text, got)
	}
}

func TestWikiMarkupToADF_NestedInlineMarks(t *testing.T) {
	result, err := WikiMarkupToADF("*_Bold Italic_*")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "Bold Italic" {
		t.Errorf("expected nested mark text, got %q", adfNodeText(t, nodes[0]))
	}
	if !adfNodeHasMark(t, nodes[0], "strong") {
		t.Error("expected strong mark")
	}
	if !adfNodeHasMark(t, nodes[0], "em") {
		t.Error("expected em mark")
	}
}

func TestWikiMarkupToADF_LinkLabelWithNestedMarkup(t *testing.T) {
	result, err := WikiMarkupToADF("[*bold label*|https://jira.atlassian.com]")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "bold label" {
		t.Errorf("expected nested link label text, got %q", adfNodeText(t, nodes[0]))
	}
	if !adfNodeHasMark(t, nodes[0], "strong") {
		t.Error("expected link label to retain nested strong mark")
	}
	if got := adfNodeLinkHref(t, nodes[0]); got != "https://jira.atlassian.com" {
		t.Errorf("expected link label href, got %q", got)
	}
}

// --- Word-boundary: no false positives ---

func TestWikiMarkupToADF_NoFalseStrikethrough(t *testing.T) {
	tests := []struct {
		name   string
		markup string
	}{
		{"hostname", "compute-node-example"},
		{"hyphenated word", "well-known-fact"},
		{"uuid fragment", "a1b2-c3d4-e5f6"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := WikiMarkupToADF(tt.markup)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			nodes := adfTextNodes(t, result, 0)
			if len(nodes) != 1 {
				t.Fatalf("expected 1 text node (no marks), got %d", len(nodes))
			}
			if adfNodeMark(t, nodes[0]) != "" {
				t.Errorf("expected no marks on %q, got mark %q", tt.markup, adfNodeMark(t, nodes[0]))
			}
			if adfNodeText(t, nodes[0]) != tt.markup {
				t.Errorf("expected text %q, got %q", tt.markup, adfNodeText(t, nodes[0]))
			}
		})
	}
}

func TestWikiMarkupToADF_NoFalseBold(t *testing.T) {
	// Asterisks inside words should not trigger bold
	result, err := WikiMarkupToADF("file*name*here")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "file*name*here" {
		t.Errorf("expected literal 'file*name*here', got %q", adfNodeText(t, nodes[0]))
	}
}

func TestWikiMarkupToADF_NoFalseUnderline(t *testing.T) {
	result, err := WikiMarkupToADF("a+b+c")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "a+b+c" {
		t.Errorf("expected literal 'a+b+c', got %q", adfNodeText(t, nodes[0]))
	}
}

// --- Block-level: bold lines not misidentified as lists ---

func TestWikiMarkupToADF_BoldLineIsNotList(t *testing.T) {
	markup := "*Instance details*"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	types := adfBlockTypes(t, result)
	if len(types) != 1 || types[0] != "paragraph" {
		t.Errorf("expected [paragraph], got %v", types)
	}
}

func TestWikiMarkupToADF_BoldLineFollowedByList(t *testing.T) {
	markup := `*Service alert*
- +Issue category+: Other
- +Summary+: test`

	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	types := adfBlockTypes(t, result)
	if len(types) != 2 {
		t.Fatalf("expected 2 blocks, got %v", types)
	}
	if types[0] != "paragraph" {
		t.Errorf("expected first block to be paragraph, got %q", types[0])
	}
	if types[1] != "bulletList" {
		t.Errorf("expected second block to be bulletList, got %q", types[1])
	}
}

func TestWikiMarkupToADF_ListDoesNotConsumeNonListLines(t *testing.T) {
	markup := `- item 1
- item 2
*Bold header*
- item 3`

	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	types := adfBlockTypes(t, result)
	// Should be: bulletList (2 items), paragraph (bold), bulletList (1 item)
	if len(types) != 3 {
		t.Fatalf("expected 3 blocks, got %v", types)
	}
	if types[0] != "bulletList" {
		t.Errorf("expected first block bulletList, got %q", types[0])
	}
	if types[1] != "paragraph" {
		t.Errorf("expected second block paragraph, got %q", types[1])
	}
	if types[2] != "bulletList" {
		t.Errorf("expected third block bulletList, got %q", types[2])
	}
}

// --- Newline handling in paragraphs ---

func TestWikiMarkupToADF_ParagraphNewlinesCreateHardBreaks(t *testing.T) {
	markup := "line one\nline two\nline three"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	types := adfBlockTypes(t, result)
	if len(types) != 1 || types[0] != "paragraph" {
		t.Fatalf("expected [paragraph], got %v", types)
	}
	content := result["content"].([]any)
	para := content[0].(map[string]any)
	nodes := para["content"].([]any)
	// Expect: text("line one"), hardBreak, text("line two"), hardBreak, text("line three")
	hardBreaks := 0
	for _, n := range nodes {
		node := n.(map[string]any)
		if node["type"] == "hardBreak" {
			hardBreaks++
		}
	}
	if hardBreaks != 2 {
		t.Errorf("expected 2 hardBreaks, got %d (nodes: %d)", hardBreaks, len(nodes))
	}
}

// --- Headings ---

func TestWikiMarkupToADF_Heading(t *testing.T) {
	tests := []struct {
		markup string
		level  int
	}{
		{"h1. Heading One", 1},
		{"h2. Heading Two", 2},
		{"h3. Heading Three", 3},
		{"h4. Heading Four", 4},
		{"h5. Heading Five", 5},
		{"h6. Heading Six", 6},
	}
	for _, tt := range tests {
		t.Run(tt.markup, func(t *testing.T) {
			result, err := WikiMarkupToADF(tt.markup)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			content := result["content"].([]any)
			if len(content) != 1 {
				t.Fatalf("expected 1 heading, got %d", len(content))
			}
			heading := content[0].(map[string]any)
			if heading["type"] != "heading" {
				t.Errorf("expected heading type, got %v", heading["type"])
			}
			attrs := heading["attrs"].(map[string]any)
			if attrs["level"] != tt.level {
				t.Errorf("expected level %d, got %v", tt.level, attrs["level"])
			}
		})
	}
}

// --- Lists ---

func TestWikiMarkupToADF_BulletList(t *testing.T) {
	markup := "* Item 1\n* Item 2\n* Item 3"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 list, got %d", len(content))
	}
	list := content[0].(map[string]any)
	if list["type"] != "bulletList" {
		t.Errorf("expected bulletList, got %v", list["type"])
	}
	items := list["content"].([]any)
	if len(items) != 3 {
		t.Errorf("expected 3 items, got %d", len(items))
	}
}

func TestWikiMarkupToADF_DashBulletList(t *testing.T) {
	markup := "- Item 1\n- Item 2"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 list, got %d", len(content))
	}
	list := content[0].(map[string]any)
	if list["type"] != "bulletList" {
		t.Errorf("expected bulletList, got %v", list["type"])
	}
}

func TestWikiMarkupToADF_OrderedList(t *testing.T) {
	markup := "# First\n# Second\n# Third"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 list, got %d", len(content))
	}
	list := content[0].(map[string]any)
	if list["type"] != "orderedList" {
		t.Errorf("expected orderedList, got %v", list["type"])
	}
	items := list["content"].([]any)
	if len(items) != 3 {
		t.Errorf("expected 3 items, got %d", len(items))
	}
}

func TestWikiMarkupToADF_ListWithInlineMarks(t *testing.T) {
	markup := "- +Hostname+: compute-node-0001"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	list := content[0].(map[string]any)
	items := list["content"].([]any)
	item := items[0].(map[string]any)
	itemPara := item["content"].([]any)[0].(map[string]any)
	itemNodes := itemPara["content"].([]any)

	// Should have underlined "Hostname" and literal text including the hostname
	foundUnderline := false
	for _, n := range itemNodes {
		node := n.(map[string]any)
		if marks, ok := node["marks"]; ok {
			markList := marks.([]any)
			if len(markList) > 0 {
				markType := markList[0].(map[string]any)["type"]
				if markType == "underline" && node["text"] == "Hostname" {
					foundUnderline = true
				}
			}
		}
	}
	if !foundUnderline {
		t.Error("expected underlined 'Hostname' in list item")
	}
}

// --- Block elements ---

func TestWikiMarkupToADF_CodeBlock(t *testing.T) {
	markup := "{code:java}\npublic class Example {\n    // code here\n}\n{code}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 code block, got %d", len(content))
	}
	codeBlock := content[0].(map[string]any)
	if codeBlock["type"] != "codeBlock" {
		t.Errorf("expected codeBlock type, got %v", codeBlock["type"])
	}
	attrs := codeBlock["attrs"].(map[string]any)
	if attrs["language"] != "java" {
		t.Errorf("expected language 'java', got %v", attrs["language"])
	}
}

func TestWikiMarkupToADF_NoFormatBlock(t *testing.T) {
	markup := "{noformat}\nplain text\nno formatting\n{noformat}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 code block, got %d", len(content))
	}
	if content[0].(map[string]any)["type"] != "codeBlock" {
		t.Errorf("expected codeBlock type, got %v", content[0].(map[string]any)["type"])
	}
}

func TestWikiMarkupToADF_Blockquote(t *testing.T) {
	markup := "{quote}\nThis is a quote\n{quote}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 blockquote, got %d", len(content))
	}
	if content[0].(map[string]any)["type"] != "blockquote" {
		t.Errorf("expected blockquote type, got %v", content[0].(map[string]any)["type"])
	}
}

func TestWikiMarkupToADF_BlockquoteBq(t *testing.T) {
	result, err := WikiMarkupToADF("bq. This is a quote")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 blockquote, got %d", len(content))
	}
	if content[0].(map[string]any)["type"] != "blockquote" {
		t.Errorf("expected blockquote type, got %v", content[0].(map[string]any)["type"])
	}
}

func TestWikiMarkupToADF_HorizontalRule(t *testing.T) {
	for _, markup := range []string{"----", "____", "****"} {
		t.Run(markup, func(t *testing.T) {
			result, err := WikiMarkupToADF(markup)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			content := result["content"].([]any)
			if len(content) != 1 {
				t.Fatalf("expected 1 rule, got %d", len(content))
			}
			if content[0].(map[string]any)["type"] != "rule" {
				t.Errorf("expected rule type, got %v", content[0].(map[string]any)["type"])
			}
		})
	}
}

func TestWikiMarkupToADF_Table(t *testing.T) {
	markup := "||Header 1||Header 2||\n|Cell 1|Cell 2|\n|Cell 3|Cell 4|"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 table, got %d", len(content))
	}
	table := content[0].(map[string]any)
	if table["type"] != "table" {
		t.Errorf("expected table type, got %v", table["type"])
	}
	rows := table["content"].([]any)
	if len(rows) != 3 {
		t.Errorf("expected 3 rows, got %d", len(rows))
	}
	headerRow := rows[0].(map[string]any)
	headerCells := headerRow["content"].([]any)
	if len(headerCells) != 2 {
		t.Errorf("expected 2 header cells, got %d", len(headerCells))
	}
	if headerCells[0].(map[string]any)["type"] != "tableHeader" {
		t.Errorf("expected tableHeader, got %v", headerCells[0].(map[string]any)["type"])
	}
}

func TestWikiMarkupToADF_TablePreservesEmptyMiddleCell(t *testing.T) {
	markup := "|Cell 1||Cell 3|"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	table := result["content"].([]any)[0].(map[string]any)
	row := table["content"].([]any)[0].(map[string]any)
	cells := row["content"].([]any)
	if len(cells) != 3 {
		t.Fatalf("expected 3 cells, got %d", len(cells))
	}

	secondCell := cells[1].(map[string]any)
	paragraph := secondCell["content"].([]any)[0].(map[string]any)
	if got := len(paragraph["content"].([]any)); got != 0 {
		t.Errorf("expected empty middle cell paragraph content, got %d nodes", got)
	}
}

func TestWikiMarkupToADF_TablePreservesEmptyHeaderCell(t *testing.T) {
	markup := "||Header 1||||Header 3||"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	table := result["content"].([]any)[0].(map[string]any)
	row := table["content"].([]any)[0].(map[string]any)
	cells := row["content"].([]any)
	if len(cells) != 3 {
		t.Fatalf("expected 3 header cells, got %d", len(cells))
	}
	if cells[1].(map[string]any)["type"] != "tableHeader" {
		t.Errorf("expected empty middle header cell to remain tableHeader, got %v", cells[1].(map[string]any)["type"])
	}
}

func TestWikiMarkupToADF_TablePreservesConsecutiveEmptyCells(t *testing.T) {
	markup := "|A|||D|"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	table := result["content"].([]any)[0].(map[string]any)
	row := table["content"].([]any)[0].(map[string]any)
	cells := row["content"].([]any)
	if len(cells) != 4 {
		t.Fatalf("expected 4 cells, got %d", len(cells))
	}

	for _, idx := range []int{1, 2} {
		paragraph := cells[idx].(map[string]any)["content"].([]any)[0].(map[string]any)
		if got := len(paragraph["content"].([]any)); got != 0 {
			t.Errorf("expected cell %d to be empty, got %d nodes", idx, got)
		}
	}
}

// --- Complex representative service ticket document ---

func TestWikiMarkupToADF_RepresentativeTicketStructure(t *testing.T) {
	markup := `*Refer to the comments for issue specifics*

*Instance details*
- +Hostname+: compute-node-0001
- +Service Instance Name+: compute-node-0001
- +Asset Serial Number+: EXAMPLE-SERIAL-0001

*Service alert*
- +Issue category+: Other
- +Summary+: Example alert

*Links*
- +Maestro+: [Monitor|https://maestro.example.com/monitor/node?nodeId=test]
- +Previous ticket+: N/A

*Instructions*
To take action, transition the ticket status to any of the following statuses:
- {{CLOSED}} : Confirm the request is complete
- {{WORK IN PROGRESS}} : Continue the requested work if necessary`

	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	types := adfBlockTypes(t, result)
	t.Logf("Block types: %v", types)

	// Count expected block types
	paragraphs := 0
	bulletLists := 0
	for _, typ := range types {
		switch typ {
		case "paragraph":
			paragraphs++
		case "bulletList":
			bulletLists++
		}
	}

	// Bold headers (*text*) should be paragraphs, not lists
	if paragraphs < 5 {
		t.Errorf("expected at least 5 paragraphs (bold headers + instructions text), got %d", paragraphs)
	}
	if bulletLists < 4 {
		t.Errorf("expected at least 4 bullet lists, got %d", bulletLists)
	}

	// The hostname inside a list item should NOT have strikethrough on the hyphenated parts
	// Verify the first bold header is actually a paragraph with bold mark
	firstNodes := adfTextNodes(t, result, 0)
	if len(firstNodes) != 1 {
		t.Fatalf("expected 1 node in first paragraph, got %d", len(firstNodes))
	}
	if adfNodeMark(t, firstNodes[0]) != "strong" {
		t.Errorf("expected bold on first paragraph, got mark %q", adfNodeMark(t, firstNodes[0]))
	}
}

// --- Complex document with all block types ---

func TestWikiMarkupToADF_ComplexDocument(t *testing.T) {
	markup := `h1. Project Overview

This is a *bold* statement with _italic_ text.

bq. Important quote

* List item 1
* List item 2

# Numbered 1
# Numbered 2

{code:go}
func main() {
    fmt.Println("Hello")
}
{code}

||Header||Value||
|Name|Test|

----`

	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	types := adfBlockTypes(t, result)
	t.Logf("Block types: %v", types)

	expected := map[string]bool{
		"heading":     false,
		"paragraph":   false,
		"blockquote":  false,
		"bulletList":  false,
		"orderedList": false,
		"codeBlock":   false,
		"table":       false,
		"rule":        false,
	}
	for _, typ := range types {
		expected[typ] = true
	}
	for typ, found := range expected {
		if !found {
			t.Errorf("expected block type %q not found", typ)
		}
	}
}

// --- Round-trip and JSON ---

func TestWikiMarkupToADF_RoundTrip(t *testing.T) {
	markup := `h1. Test Heading

This is *bold* and _italic_ text with a [link|http://example.com].

* Bullet 1
* Bullet 2

{code:java}
System.out.println("test");
{code}`

	adf, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("Wiki->ADF failed: %v", err)
	}
	wikiResult, err := ADFToWikiMarkup(adf)
	if err != nil {
		t.Fatalf("ADF->Wiki failed: %v", err)
	}
	t.Logf("Original:\n%s\n\nRound-trip result:\n%s", markup, wikiResult)
	if wikiResult == "" {
		t.Error("round-trip result is empty")
	}
}

func TestWikiMarkupToADF_ColorMacro(t *testing.T) {
	result, err := WikiMarkupToADF("{color:#ccc}/Automation/{color}")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	node := nodes[0].(map[string]any)
	if node["text"] != "/Automation/" {
		t.Errorf("expected text '/Automation/', got %q", node["text"])
	}
	marks := node["marks"].([]any)
	if len(marks) != 1 {
		t.Fatalf("expected 1 mark, got %d", len(marks))
	}
	mark := marks[0].(map[string]any)
	if mark["type"] != "textColor" {
		t.Errorf("expected textColor mark, got %v", mark["type"])
	}
	attrs := mark["attrs"].(map[string]any)
	if attrs["color"] != "#cccccc" {
		t.Errorf("expected color '#cccccc', got %v", attrs["color"])
	}
}

func TestWikiMarkupToADF_ColorMacroWithSurroundingText(t *testing.T) {
	result, err := WikiMarkupToADF("Hello {color:red}warning{color} world")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 text nodes, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "Hello " {
		t.Errorf("expected 'Hello ', got %q", adfNodeText(t, nodes[0]))
	}
	if adfNodeText(t, nodes[1]) != "warning" {
		t.Errorf("expected 'warning', got %q", adfNodeText(t, nodes[1]))
	}
	colorMark := nodes[1].(map[string]any)["marks"].([]any)[0].(map[string]any)
	if colorMark["type"] != "textColor" {
		t.Errorf("expected textColor, got %v", colorMark["type"])
	}
	if adfNodeText(t, nodes[2]) != " world" {
		t.Errorf("expected ' world', got %q", adfNodeText(t, nodes[2]))
	}
}

func TestWikiMarkupToADF_ColorMacroWithNestedMarkup(t *testing.T) {
	result, err := WikiMarkupToADF("{color:#ccc}*bold inside color*{color}")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	node := nodes[0].(map[string]any)
	if node["text"] != "bold inside color" {
		t.Errorf("expected 'bold inside color', got %q", node["text"])
	}
	marks := node["marks"].([]any)
	if len(marks) != 2 {
		t.Fatalf("expected 2 marks (textColor + strong), got %d", len(marks))
	}
	markTypes := map[string]bool{}
	for _, m := range marks {
		markTypes[m.(map[string]any)["type"].(string)] = true
	}
	if !markTypes["textColor"] {
		t.Error("expected textColor mark")
	}
	if !markTypes["strong"] {
		t.Error("expected strong mark")
	}
}

func TestWikiMarkupToADF_ColorMacroNamedColor(t *testing.T) {
	result, err := WikiMarkupToADF("{color:blue}info{color}")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 node, got %d", len(nodes))
	}
	mark := nodes[0].(map[string]any)["marks"].([]any)[0].(map[string]any)
	attrs := mark["attrs"].(map[string]any)
	if attrs["color"] != "#0000ff" {
		t.Errorf("expected color '#0000ff', got %v", attrs["color"])
	}
}

func TestWikiMarkupToADF_ColorMacroGreenNamedColor(t *testing.T) {
	result, err := WikiMarkupToADF("{color:green}PASSED{color}")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 node, got %d", len(nodes))
	}
	mark := nodes[0].(map[string]any)["marks"].([]any)[0].(map[string]any)
	attrs := mark["attrs"].(map[string]any)
	if attrs["color"] != "#008000" {
		t.Errorf("expected color '#008000', got %v", attrs["color"])
	}
}

func TestWikiMarkupToADF_JiraCommentSig(t *testing.T) {
	// The actual signature used in breakfix workflow scripts
	markup := "Some comment text\n\n{color:#ccc}/Automation/{color}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	types := adfBlockTypes(t, result)
	if len(types) != 2 {
		t.Fatalf("expected 2 blocks, got %v", types)
	}
	// Second paragraph should contain the colored text
	nodes := adfTextNodes(t, result, 1)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 node in color paragraph, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "/Automation/" {
		t.Errorf("expected '/Automation/', got %q", adfNodeText(t, nodes[0]))
	}
	mark := nodes[0].(map[string]any)["marks"].([]any)[0].(map[string]any)
	if mark["type"] != "textColor" {
		t.Errorf("expected textColor mark, got %v", mark["type"])
	}
}

// --- Escape characters ---

func TestWikiMarkupToADF_EscapedBold(t *testing.T) {
	result, err := WikiMarkupToADF(`\*not bold\*`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "*not bold*" {
		t.Errorf("expected '*not bold*', got %q", adfNodeText(t, nodes[0]))
	}
	if adfNodeMark(t, nodes[0]) != "" {
		t.Errorf("expected no marks, got %q", adfNodeMark(t, nodes[0]))
	}
}

func TestWikiMarkupToADF_EscapedCurlyBrace(t *testing.T) {
	result, err := WikiMarkupToADF(`\{color:red\}text\{color\}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "{color:red}text{color}" {
		t.Errorf("expected '{color:red}text{color}', got %q", adfNodeText(t, nodes[0]))
	}
}

func TestWikiMarkupToADF_EscapedMixed(t *testing.T) {
	// Escaped underscore should not produce italic
	result, err := WikiMarkupToADF(`hello \_world\_`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "hello _world_" {
		t.Errorf("expected 'hello _world_', got %q", adfNodeText(t, nodes[0]))
	}
}

// --- Line breaks (\\) ---

func TestWikiMarkupToADF_WikiLineBreak(t *testing.T) {
	markup := `line one\\line two`
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	para := content[0].(map[string]any)
	nodes := para["content"].([]any)
	// Expect: text("line one"), hardBreak, text("line two")
	hardBreaks := 0
	for _, n := range nodes {
		if n.(map[string]any)["type"] == "hardBreak" {
			hardBreaks++
		}
	}
	if hardBreaks != 1 {
		t.Errorf("expected 1 hardBreak, got %d", hardBreaks)
	}
}

// --- Bare URL links ---

func TestWikiMarkupToADF_BareURLLink(t *testing.T) {
	result, err := WikiMarkupToADF("Visit [http://example.com] now")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 text nodes, got %d", len(nodes))
	}
	linkNode := nodes[1].(map[string]any)
	if linkNode["text"] != "http://example.com" {
		t.Errorf("expected link text 'http://example.com', got %v", linkNode["text"])
	}
	marks := linkNode["marks"].([]any)
	attrs := marks[0].(map[string]any)["attrs"].(map[string]any)
	if attrs["href"] != "http://example.com" {
		t.Errorf("expected href 'http://example.com', got %v", attrs["href"])
	}
}

func TestWikiMarkupToADF_BareHTTPSLink(t *testing.T) {
	result, err := WikiMarkupToADF("[https://jira.atlassian.com/browse/X]")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	linkNode := nodes[0].(map[string]any)
	if linkNode["text"] != "https://jira.atlassian.com/browse/X" {
		t.Errorf("expected link text, got %v", linkNode["text"])
	}
}

func TestWikiMarkupToADF_BareMailtoLink(t *testing.T) {
	result, err := WikiMarkupToADF("[mailto:user@example.com]")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	attrs := nodes[0].(map[string]any)["marks"].([]any)[0].(map[string]any)["attrs"].(map[string]any)
	if attrs["href"] != "mailto:user@example.com" {
		t.Errorf("expected mailto href, got %v", attrs["href"])
	}
}

func TestWikiMarkupToADF_BracketsNotLink(t *testing.T) {
	// Brackets without a URL scheme should remain literal
	result, err := WikiMarkupToADF("[not a link]")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	nodes := adfTextNodes(t, result, 0)
	if len(nodes) != 1 {
		t.Fatalf("expected 1 text node, got %d", len(nodes))
	}
	if adfNodeText(t, nodes[0]) != "[not a link]" {
		t.Errorf("expected literal '[not a link]', got %q", adfNodeText(t, nodes[0]))
	}
	if adfNodeMark(t, nodes[0]) != "" {
		t.Errorf("expected no marks on non-link brackets")
	}
}

// --- Panel macros ---

func TestWikiMarkupToADF_InfoPanel(t *testing.T) {
	markup := "{info}\nThis is informational.\n{info}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 block, got %d", len(content))
	}
	panel := content[0].(map[string]any)
	if panel["type"] != "panel" {
		t.Errorf("expected panel type, got %v", panel["type"])
	}
	attrs := panel["attrs"].(map[string]any)
	if attrs["panelType"] != "info" {
		t.Errorf("expected panelType 'info', got %v", attrs["panelType"])
	}
}

func TestWikiMarkupToADF_WarningPanel(t *testing.T) {
	markup := "{warning}\nDanger ahead!\n{warning}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	panel := result["content"].([]any)[0].(map[string]any)
	attrs := panel["attrs"].(map[string]any)
	if attrs["panelType"] != "warning" {
		t.Errorf("expected panelType 'warning', got %v", attrs["panelType"])
	}
}

func TestWikiMarkupToADF_NotePanel(t *testing.T) {
	markup := "{note}\nRemember this.\n{note}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	panel := result["content"].([]any)[0].(map[string]any)
	if panel["attrs"].(map[string]any)["panelType"] != "note" {
		t.Errorf("expected panelType 'note'")
	}
}

func TestWikiMarkupToADF_TipPanel(t *testing.T) {
	markup := "{tip}\nHere's a tip.\n{tip}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	panel := result["content"].([]any)[0].(map[string]any)
	attrs := panel["attrs"].(map[string]any)
	if attrs["panelType"] != "success" {
		t.Errorf("expected panelType 'success' (tip maps to success), got %v", attrs["panelType"])
	}
}

func TestWikiMarkupToADF_PanelMacro(t *testing.T) {
	markup := "{panel}\nPanel content with *bold*.\n{panel}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	panel := result["content"].([]any)[0].(map[string]any)
	if panel["type"] != "panel" {
		t.Errorf("expected panel type, got %v", panel["type"])
	}
	if panel["attrs"].(map[string]any)["panelType"] != "info" {
		t.Errorf("expected panelType 'info' for {panel}")
	}
	// Inner content should have parsed the bold markup
	innerPara := panel["content"].([]any)[0].(map[string]any)
	innerNodes := innerPara["content"].([]any)
	foundBold := false
	for _, n := range innerNodes {
		node := n.(map[string]any)
		if marks, ok := node["marks"]; ok {
			for _, m := range marks.([]any) {
				if m.(map[string]any)["type"] == "strong" {
					foundBold = true
				}
			}
		}
	}
	if !foundBold {
		t.Error("expected bold markup inside panel content")
	}
}

func TestWikiMarkupToADF_PanelWithTitle(t *testing.T) {
	markup := "{panel:title=My Title}\nSome content.\n{panel}"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	panel := result["content"].([]any)[0].(map[string]any)
	if panel["type"] != "panel" {
		t.Errorf("expected panel type, got %v", panel["type"])
	}
}

// --- Nested lists ---

func TestWikiMarkupToADF_NestedBulletList(t *testing.T) {
	markup := "* Item 1\n** Nested 1\n** Nested 2\n* Item 2"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	content := result["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("expected 1 list, got %d", len(content))
	}
	list := content[0].(map[string]any)
	if list["type"] != "bulletList" {
		t.Errorf("expected bulletList, got %v", list["type"])
	}
	items := list["content"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 top-level items, got %d", len(items))
	}
	// First item should have paragraph + nested bulletList
	firstItem := items[0].(map[string]any)
	firstContent := firstItem["content"].([]any)
	if len(firstContent) != 2 {
		t.Fatalf("expected 2 content nodes in first item (paragraph + sub-list), got %d", len(firstContent))
	}
	subList := firstContent[1].(map[string]any)
	if subList["type"] != "bulletList" {
		t.Errorf("expected nested bulletList, got %v", subList["type"])
	}
	subItems := subList["content"].([]any)
	if len(subItems) != 2 {
		t.Errorf("expected 2 nested items, got %d", len(subItems))
	}
}

func TestWikiMarkupToADF_NestedOrderedList(t *testing.T) {
	markup := "# First\n## Sub A\n## Sub B\n# Second"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	list := result["content"].([]any)[0].(map[string]any)
	if list["type"] != "orderedList" {
		t.Errorf("expected orderedList, got %v", list["type"])
	}
	items := list["content"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 top-level items, got %d", len(items))
	}
	firstContent := items[0].(map[string]any)["content"].([]any)
	if len(firstContent) != 2 {
		t.Fatalf("expected paragraph + sub-list, got %d nodes", len(firstContent))
	}
	subList := firstContent[1].(map[string]any)
	if subList["type"] != "orderedList" {
		t.Errorf("expected nested orderedList, got %v", subList["type"])
	}
}

func TestWikiMarkupToADF_MixedNestedList(t *testing.T) {
	markup := "# Step 1\n#* Bullet under ordered\n#* Another bullet\n# Step 2"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	list := result["content"].([]any)[0].(map[string]any)
	if list["type"] != "orderedList" {
		t.Errorf("expected orderedList, got %v", list["type"])
	}
	items := list["content"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 top-level items, got %d", len(items))
	}
	firstContent := items[0].(map[string]any)["content"].([]any)
	if len(firstContent) != 2 {
		t.Fatalf("expected paragraph + sub-list, got %d nodes", len(firstContent))
	}
	subList := firstContent[1].(map[string]any)
	if subList["type"] != "bulletList" {
		t.Errorf("expected nested bulletList (from #*), got %v", subList["type"])
	}
}

func TestWikiMarkupToADF_FlatListUnchanged(t *testing.T) {
	// Existing flat list behavior should be preserved
	markup := "* A\n* B\n* C"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	list := result["content"].([]any)[0].(map[string]any)
	items := list["content"].([]any)
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
	// Each item should have only a paragraph, no sub-lists
	for i, item := range items {
		content := item.(map[string]any)["content"].([]any)
		if len(content) != 1 {
			t.Errorf("item %d: expected 1 content node (paragraph only), got %d", i, len(content))
		}
	}
}

func TestWikiMarkupToADF_JSON(t *testing.T) {
	markup := "This is *bold* text"
	result, err := WikiMarkupToADF(markup)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	jsonBytes, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("failed to marshal to JSON: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(jsonBytes, &decoded); err != nil {
		t.Fatalf("failed to unmarshal JSON: %v", err)
	}
	if decoded["type"] != "doc" {
		t.Errorf("expected type 'doc' after JSON round-trip, got %v", decoded["type"])
	}
}
