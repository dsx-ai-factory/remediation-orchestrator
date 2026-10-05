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
	"strings"
)

var jiraWikiNamedColors = map[string]string{
	"black":   "#000000",
	"blue":    "#0000ff",
	"cyan":    "#00ffff",
	"gray":    "#808080",
	"green":   "#008000",
	"grey":    "#808080",
	"lime":    "#00ff00",
	"magenta": "#ff00ff",
	"maroon":  "#800000",
	"navy":    "#000080",
	"olive":   "#808000",
	"orange":  "#ffa500",
	"pink":    "#ffc0cb",
	"purple":  "#800080",
	"red":     "#ff0000",
	"silver":  "#c0c0c0",
	"teal":    "#008080",
	"white":   "#ffffff",
	"yellow":  "#ffff00",
}

// isWordChar returns true for alphanumeric characters.
func isWordChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func normalizeWikiColorForADF(color string) string {
	color = strings.TrimSpace(color)
	if color == "" {
		return ""
	}

	lower := strings.ToLower(color)
	if hex, ok := jiraWikiNamedColors[lower]; ok {
		return hex
	}

	if strings.HasPrefix(lower, "#") {
		hex := lower[1:]
		switch len(hex) {
		case 3:
			if isHexDigit(hex[0]) && isHexDigit(hex[1]) && isHexDigit(hex[2]) {
				return "#" + strings.Repeat(string(hex[0]), 2) +
					strings.Repeat(string(hex[1]), 2) +
					strings.Repeat(string(hex[2]), 2)
			}
		case 6:
			if isHexDigit(hex[0]) && isHexDigit(hex[1]) && isHexDigit(hex[2]) &&
				isHexDigit(hex[3]) && isHexDigit(hex[4]) && isHexDigit(hex[5]) {
				return "#" + hex
			}
		}
	}

	return color
}

// isOpeningMark checks whether position pos in text is a valid opening delimiter
// for a wiki markup inline mark. The delimiter must be at the start of the string
// or preceded by a non-word character, and the next character must not be whitespace.
func isOpeningMark(text string, pos int) bool {
	if pos > 0 && isWordChar(text[pos-1]) {
		return false
	}
	if pos+1 >= len(text) || text[pos+1] == ' ' {
		return false
	}
	return true
}

// isClosingMark checks whether position pos in text is a valid closing delimiter.
// The delimiter must be at the end of the string or followed by a non-word character,
// and the previous character must not be whitespace.
func isClosingMark(text string, pos int) bool {
	if pos+1 < len(text) && isWordChar(text[pos+1]) {
		return false
	}
	if pos == 0 || text[pos-1] == ' ' {
		return false
	}
	return true
}

// isListLine returns true if the line looks like a wiki markup list item:
// one or more marker characters (from the given set) followed by a space.
func isListLine(line string, markers string) bool {
	for i := 0; i < len(line); i++ {
		if !strings.ContainsRune(markers, rune(line[i])) {
			return i > 0 && line[i] == ' '
		}
	}
	return false
}

// WikiMarkupToADF converts Jira Wiki Markup to Atlassian Document Format (ADF)
// See: https://confluence.atlassian.com/display/CONF50/Confluence+Wiki+Markup
// Returns a map representing the ADF document structure
func WikiMarkupToADF(markup string) (map[string]any, error) {
	if markup == "" {
		return createEmptyADFDoc(), nil
	}

	parser := &wikiParser{
		input: markup,
	}

	return parser.parse()
}

type wikiParser struct {
	input string
}

func createEmptyADFDoc() map[string]any {
	return map[string]any{
		"version": 1,
		"type":    "doc",
		"content": []any{},
	}
}

func (p *wikiParser) parse() (map[string]any, error) {
	doc := createEmptyADFDoc()
	content := []any{}

	// Split into blocks by double newlines, but preserve block-level constructs
	blocks := p.parseBlocks()

	for _, block := range blocks {
		if node := p.convertBlock(block); node != nil {
			content = append(content, node)
		}
	}

	doc["content"] = content
	return doc, nil
}

type blockType int

const (
	blockParagraph blockType = iota
	blockHeading
	blockBulletList
	blockOrderedList
	blockCodeBlock
	blockQuote
	blockTable
	blockRule
	blockPanel
)

type block struct {
	blockType blockType
	content   string
	metadata  map[string]string
	lines     []string
}

func (p *wikiParser) parseBlocks() []block {
	var blocks []block
	lines := strings.Split(p.input, "\n")
	i := 0

	for i < len(lines) {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// Skip empty lines
		if trimmed == "" {
			i++
			continue
		}

		// Horizontal rule
		if isRule(trimmed) {
			blocks = append(blocks, block{blockType: blockRule})
			i++
			continue
		}

		// Heading
		if strings.HasPrefix(trimmed, "h") && len(trimmed) > 2 && trimmed[1] >= '1' && trimmed[1] <= '6' && trimmed[2] == '.' {
			level := string(trimmed[1])
			content := strings.TrimSpace(trimmed[3:])
			blocks = append(blocks, block{
				blockType: blockHeading,
				content:   content,
				metadata:  map[string]string{"level": level},
			})
			i++
			continue
		}

		// Code block with {code:lang}
		if strings.HasPrefix(trimmed, "{code") {
			codeBlock, newIdx := p.parseCodeBlock(lines, i)
			blocks = append(blocks, codeBlock)
			i = newIdx
			continue
		}

		// Code block with {noformat}
		if strings.HasPrefix(trimmed, "{noformat}") {
			codeBlock, newIdx := p.parseNoFormatBlock(lines, i)
			blocks = append(blocks, codeBlock)
			i = newIdx
			continue
		}

		// Quote block with {quote}
		if strings.HasPrefix(trimmed, "{quote}") {
			quoteBlock, newIdx := p.parseQuoteBlock(lines, i)
			blocks = append(blocks, quoteBlock)
			i = newIdx
			continue
		}

		// Panel macros: {panel}, {info}, {note}, {warning}, {tip}
		if panelMacro, ok := parsePanelOpening(trimmed); ok {
			panelBlock, newIdx := p.parsePanelBlock(lines, i, panelMacro)
			blocks = append(blocks, panelBlock)
			i = newIdx
			continue
		}

		// Blockquote with bq.
		if strings.HasPrefix(trimmed, "bq.") {
			content := strings.TrimSpace(trimmed[3:])
			blocks = append(blocks, block{
				blockType: blockQuote,
				content:   content,
			})
			i++
			continue
		}

		// Bullet list: requires marker(s) followed by a space (e.g., "* item", "** item", "- item")
		if isListLine(trimmed, "*-") {
			listBlock, newIdx := p.parseList(lines, i, blockBulletList)
			blocks = append(blocks, listBlock)
			i = newIdx
			continue
		}

		// Ordered list: requires marker(s) followed by a space (e.g., "# item", "## item")
		if isListLine(trimmed, "#") {
			listBlock, newIdx := p.parseList(lines, i, blockOrderedList)
			blocks = append(blocks, listBlock)
			i = newIdx
			continue
		}

		// Table
		if strings.HasPrefix(trimmed, "||") || strings.HasPrefix(trimmed, "|") {
			tableBlock, newIdx := p.parseTable(lines, i)
			blocks = append(blocks, tableBlock)
			i = newIdx
			continue
		}

		// Regular paragraph
		paraBlock, newIdx := p.parseParagraph(lines, i)
		blocks = append(blocks, paraBlock)
		i = newIdx
	}

	return blocks
}

func isRule(line string) bool {
	// At least 4 hyphens, underscores, or asterisks
	return (strings.HasPrefix(line, "----") ||
		strings.HasPrefix(line, "____") ||
		strings.HasPrefix(line, "****")) &&
		len(strings.Trim(line, "-_*")) == 0
}

// parseDelimitedBlock collects lines between startIdx+1 and a line matching closingTag.
func parseDelimitedBlock(lines []string, startIdx int, closingTag string) ([]string, int) {
	var collected []string
	i := startIdx + 1
	for i < len(lines) {
		if strings.TrimSpace(lines[i]) == closingTag {
			i++
			break
		}
		collected = append(collected, lines[i])
		i++
	}
	return collected, i
}

func (p *wikiParser) parseCodeBlock(lines []string, startIdx int) (block, int) {
	firstLine := strings.TrimSpace(lines[startIdx])
	var language string
	if idx := strings.IndexByte(firstLine, ':'); idx > 0 {
		language = strings.TrimSuffix(firstLine[idx+1:], "}")
	}

	collected, nextIdx := parseDelimitedBlock(lines, startIdx, "{code}")
	return block{
		blockType: blockCodeBlock,
		content:   strings.Join(collected, "\n"),
		metadata:  map[string]string{"language": language},
	}, nextIdx
}

func (p *wikiParser) parseNoFormatBlock(lines []string, startIdx int) (block, int) {
	collected, nextIdx := parseDelimitedBlock(lines, startIdx, "{noformat}")
	return block{
		blockType: blockCodeBlock,
		content:   strings.Join(collected, "\n"),
		metadata:  map[string]string{},
	}, nextIdx
}

func (p *wikiParser) parseQuoteBlock(lines []string, startIdx int) (block, int) {
	collected, nextIdx := parseDelimitedBlock(lines, startIdx, "{quote}")
	return block{
		blockType: blockQuote,
		content:   strings.Join(collected, "\n"),
	}, nextIdx
}

// parsePanelOpening checks if a line opens a panel-style macro ({panel}, {info}, {note}, {warning}, {tip}).
// Returns the macro name (e.g. "info", "warning") and true if matched.
func parsePanelOpening(line string) (string, bool) {
	for _, macro := range []string{"info", "note", "warning", "tip"} {
		if line == "{"+macro+"}" {
			return macro, true
		}
	}
	if len(line) > 6 && strings.HasPrefix(line, "{panel") && (line == "{panel}" || line[6] == ':') && line[len(line)-1] == '}' {
		return "panel", true
	}
	return "", false
}

func (p *wikiParser) parsePanelBlock(lines []string, startIdx int, macro string) (block, int) {
	panelType := macro
	switch macro {
	case "tip":
		panelType = "success"
	case "panel":
		panelType = "info"
	}

	collected, nextIdx := parseDelimitedBlock(lines, startIdx, "{"+macro+"}")
	return block{
		blockType: blockPanel,
		content:   strings.Join(collected, "\n"),
		metadata:  map[string]string{"panelType": panelType},
	}, nextIdx
}

func (p *wikiParser) createPanel(text, panelType string) map[string]any {
	return map[string]any{
		"type": "panel",
		"attrs": map[string]any{
			"panelType": panelType,
		},
		"content": p.parseInnerParagraphs(text),
	}
}

func (p *wikiParser) parseList(lines []string, startIdx int, listType blockType) (block, int) {
	var listLines []string
	i := startIdx

	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			break
		}
		// Accept any list marker so mixed nested lists (e.g. #* or *#) are gathered together
		if !isListLine(line, "*-#") {
			break
		}
		listLines = append(listLines, lines[i])
		i++
	}

	return block{
		blockType: listType,
		lines:     listLines,
	}, i
}

func (p *wikiParser) parseTable(lines []string, startIdx int) (block, int) {
	var tableLines []string
	i := startIdx

	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			break
		}
		if !strings.HasPrefix(line, "||") && !strings.HasPrefix(line, "|") {
			break
		}
		tableLines = append(tableLines, line)
		i++
	}

	return block{
		blockType: blockTable,
		lines:     tableLines,
	}, i
}

func (p *wikiParser) parseParagraph(lines []string, startIdx int) (block, int) {
	var paraLines []string
	i := startIdx

	for i < len(lines) {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			break
		}
		// Stop at block-level markers
		if isBlockMarker(line) {
			break
		}
		paraLines = append(paraLines, line)
		i++
	}

	return block{
		blockType: blockParagraph,
		content:   strings.Join(paraLines, "\n"),
	}, i
}

func isBlockMarker(line string) bool {
	markers := []string{"h1.", "h2.", "h3.", "h4.", "h5.", "h6.", "bq.", "{code", "{noformat}", "{quote}", "{panel", "{info}", "{note}", "{warning}", "{tip}", "----", "****", "____"}
	for _, marker := range markers {
		if strings.HasPrefix(line, marker) {
			return true
		}
	}
	if isListLine(line, "*-") || isListLine(line, "#") {
		return true
	}
	if strings.HasPrefix(line, "||") || strings.HasPrefix(line, "|") {
		return true
	}
	return isRule(line)
}

func (p *wikiParser) convertBlock(b block) map[string]any {
	switch b.blockType {
	case blockParagraph:
		return p.createParagraph(b.content)
	case blockHeading:
		level := int(b.metadata["level"][0] - '0')
		return p.createHeading(b.content, level)
	case blockBulletList:
		return p.createBulletList(b.lines)
	case blockOrderedList:
		return p.createOrderedList(b.lines)
	case blockCodeBlock:
		return p.createCodeBlock(b.content, b.metadata["language"])
	case blockQuote:
		return p.createBlockquote(b.content)
	case blockTable:
		return p.createTable(b.lines)
	case blockRule:
		return map[string]any{"type": "rule"}
	case blockPanel:
		return p.createPanel(b.content, b.metadata["panelType"])
	}
	return nil
}

func (p *wikiParser) createParagraph(text string) map[string]any {
	// Wiki markup \\ means line break; convert before splitting on newlines.
	text = strings.ReplaceAll(text, `\\`, "\n")
	// Handle multi-line paragraphs: single newlines become hard breaks in ADF
	lines := strings.Split(text, "\n")
	var content []any
	for i, line := range lines {
		content = append(content, p.parseInline(line)...)
		if i < len(lines)-1 {
			content = append(content, map[string]any{"type": "hardBreak"})
		}
	}
	return map[string]any{
		"type":    "paragraph",
		"content": content,
	}
}

func (p *wikiParser) createHeading(text string, level int) map[string]any {
	return map[string]any{
		"type": "heading",
		"attrs": map[string]any{
			"level": level,
		},
		"content": p.parseInline(text),
	}
}

func (p *wikiParser) createBulletList(lines []string) map[string]any {
	items := p.buildNestedList(lines, 0)
	return map[string]any{
		"type":    "bulletList",
		"content": items,
	}
}

func (p *wikiParser) createOrderedList(lines []string) map[string]any {
	items := p.buildNestedList(lines, 0)
	return map[string]any{
		"type":    "orderedList",
		"content": items,
	}
}

type parsedListLine struct {
	markers  string // the raw marker prefix, e.g. "**", "#*", "*"
	depth    int
	text     string
	lastChar byte // last marker character -- determines sub-list type
}

func parseListLine(line string) parsedListLine {
	trimmed := strings.TrimSpace(line)
	depth := 0
	for depth < len(trimmed) {
		ch := trimmed[depth]
		if ch != '*' && ch != '-' && ch != '#' {
			break
		}
		depth++
	}
	text := ""
	if depth < len(trimmed) {
		text = strings.TrimSpace(trimmed[depth:])
	}
	markers := trimmed[:depth]
	var last byte
	if depth > 0 {
		last = markers[depth-1]
	}
	return parsedListLine{markers: markers, depth: depth, text: text, lastChar: last}
}

// buildNestedList recursively builds ADF listItem nodes from parsed lines.
// fromIdx is the current position in lines; baseDepth is the depth of the
// parent list (0 for top-level).
func (p *wikiParser) buildNestedList(lines []string, baseDepth int) []any {
	var items []any
	i := 0

	for i < len(lines) {
		pl := parseListLine(lines[i])

		if pl.depth <= baseDepth {
			// Belongs to a parent list -- stop
			break
		}

		if pl.depth == baseDepth+1 {
			// Direct child item
			itemContent := []any{
				map[string]any{
					"type":    "paragraph",
					"content": p.parseInline(pl.text),
				},
			}
			i++

			// Collect any deeper lines as a nested sub-list
			subStart := i
			for i < len(lines) {
				sub := parseListLine(lines[i])
				if sub.depth <= baseDepth+1 {
					break
				}
				i++
			}
			if subStart < i {
				subLines := lines[subStart:i]
				subFirst := parseListLine(subLines[0])
				subListType := "bulletList"
				if subFirst.lastChar == '#' {
					subListType = "orderedList"
				}
				subItems := p.buildNestedList(subLines, baseDepth+1)
				itemContent = append(itemContent, map[string]any{
					"type":    subListType,
					"content": subItems,
				})
			}

			items = append(items, map[string]any{
				"type":    "listItem",
				"content": itemContent,
			})
		} else {
			// Depth jumped by more than 1 (e.g. * then ***). Treat as depth baseDepth+1.
			itemContent := []any{
				map[string]any{
					"type":    "paragraph",
					"content": p.parseInline(pl.text),
				},
			}
			i++
			items = append(items, map[string]any{
				"type":    "listItem",
				"content": itemContent,
			})
		}
	}

	return items
}

func (p *wikiParser) createCodeBlock(code, language string) map[string]any {
	attrs := map[string]any{}
	if language != "" {
		attrs["language"] = language
	}

	node := map[string]any{
		"type": "codeBlock",
		"content": []any{
			map[string]any{
				"type": "text",
				"text": code,
			},
		},
	}

	if len(attrs) > 0 {
		node["attrs"] = attrs
	}

	return node
}

// parseInnerParagraphs splits text on blank lines and returns ADF paragraph nodes.
func (p *wikiParser) parseInnerParagraphs(text string) []any {
	paragraphs := strings.Split(text, "\n\n")
	var content []any
	for _, para := range paragraphs {
		para = strings.TrimSpace(para)
		if para != "" {
			content = append(content, p.createParagraph(para))
		}
	}
	if len(content) == 0 {
		content = []any{p.createParagraph("")}
	}
	return content
}

func (p *wikiParser) createBlockquote(text string) map[string]any {
	return map[string]any{
		"type":    "blockquote",
		"content": p.parseInnerParagraphs(text),
	}
}

func (p *wikiParser) createTable(lines []string) map[string]any {
	rows := []any{}

	for _, line := range lines {
		row := p.parseTableRow(line)
		if row != nil {
			rows = append(rows, row)
		}
	}

	return map[string]any{
		"type":    "table",
		"content": rows,
	}
}

func (p *wikiParser) parseTableRow(line string) map[string]any {
	line = strings.TrimSpace(line)
	cells := []any{}

	// Determine if row has headers (starts with ||)
	isHeader := strings.HasPrefix(line, "||")

	var cellTexts []string
	if isHeader {
		// Split by || while preserving interior empty cells.
		parts := strings.Split(line, "||")
		if len(parts) >= 2 {
			parts = parts[1 : len(parts)-1]
		}
		for _, part := range parts {
			cellTexts = append(cellTexts, strings.TrimSpace(part))
		}
	} else {
		// Split by | while preserving interior empty cells.
		parts := strings.Split(line, "|")
		if len(parts) >= 2 {
			parts = parts[1 : len(parts)-1]
		}
		for _, part := range parts {
			cellTexts = append(cellTexts, strings.TrimSpace(part))
		}
	}

	for _, cellText := range cellTexts {
		cellType := "tableCell"
		if isHeader {
			cellType = "tableHeader"
		}

		cells = append(cells, map[string]any{
			"type": cellType,
			"content": []any{
				map[string]any{
					"type":    "paragraph",
					"content": p.parseInline(cellText),
				},
			},
		})
	}

	if len(cells) == 0 {
		return nil
	}

	return map[string]any{
		"type":    "tableRow",
		"content": cells,
	}
}

// parseInline converts inline Wiki Markup to ADF text nodes with marks
func (p *wikiParser) parseInline(text string) []any {
	if text == "" {
		return []any{}
	}

	segments := p.tokenizeInline(text)
	nodes := make([]any, 0, len(segments))
	for _, seg := range segments {
		node := map[string]any{
			"type": "text",
			"text": seg.text,
		}
		if len(seg.marks) > 0 {
			node["marks"] = seg.marks
		}
		nodes = append(nodes, node)
	}
	return nodes
}

type textSegment struct {
	text  string
	marks []any
}

type markDef struct {
	delim byte
	mark  map[string]any
}

var singleCharMarks = []markDef{
	{'*', map[string]any{"type": "strong"}},
	{'_', map[string]any{"type": "em"}},
	{'-', map[string]any{"type": "strike"}},
	{'+', map[string]any{"type": "underline"}},
	{'^', map[string]any{"type": "subsup", "attrs": map[string]any{"type": "sup"}}},
	{'~', map[string]any{"type": "subsup", "attrs": map[string]any{"type": "sub"}}},
}

// trySingleCharMark attempts to match a single-character wiki markup delimiter
// (e.g., * for bold, - for strike) at position i in text, respecting word boundaries.
// Returns the content between delimiters and the position after the closing delimiter,
// or ("", -1) if no valid mark was found.
func trySingleCharMark(text string, i int, delim byte) (string, int) {
	if i+1 >= len(text) {
		return "", -1
	}
	if !isOpeningMark(text, i) {
		return "", -1
	}
	// Search for closing delimiter
	for j := i + 2; j < len(text); j++ {
		if text[j] == delim && isClosingMark(text, j) {
			return text[i+1 : j], j + 1
		}
	}
	return "", -1
}

func linkMark(href string) map[string]any {
	return map[string]any{
		"type":  "link",
		"attrs": map[string]any{"href": href},
	}
}

func applyInlineMark(segments []textSegment, mark map[string]any) []textSegment {
	for i := range segments {
		segments[i].marks = append(segments[i].marks, mark)
	}
	return segments
}

func (p *wikiParser) tokenizeInline(text string) []textSegment {
	var segments []textSegment
	current := ""
	i := 0

	flush := func() {
		if current != "" {
			segments = append(segments, textSegment{text: current})
			current = ""
		}
	}

	emit := func(seg textSegment) {
		flush()
		segments = append(segments, seg)
	}

	emitSegments := func(segs []textSegment) {
		flush()
		segments = append(segments, segs...)
	}

	for i < len(text) {
		if i < len(text)-1 {
			// Escape: backslash before a markup-significant character emits the literal
			if text[i] == '\\' && text[i+1] != '\\' {
				if strings.ContainsRune("*_-+^~{}[]|", rune(text[i+1])) {
					current += string(text[i+1])
					i += 2
					continue
				}
			}

			// Color macro {color:#hex}text{color} or {color:name}text{color}
			if strings.HasPrefix(text[i:], "{color:") {
				if endTag := strings.Index(text[i:], "}"); endTag > 0 {
					rest := text[i+endTag+1:]
					if closeIdx := strings.Index(rest, "{color}"); closeIdx >= 0 {
						flush()
						color := normalizeWikiColorForADF(text[i+7 : i+endTag])
						mark := map[string]any{
							"type":  "textColor",
							"attrs": map[string]any{"color": color},
						}
						emitSegments(applyInlineMark(p.tokenizeInline(rest[:closeIdx]), mark))
						i += endTag + 1 + closeIdx + len("{color}")
						continue
					}
				}
			}

			// Link: [text|url] or bare URL [http://...]
			if text[i] == '[' {
				if idx := strings.Index(text[i:], "]"); idx > 0 {
					inner := text[i+1 : i+idx]
					if parts := strings.SplitN(inner, "|", 2); len(parts) == 2 {
						emitSegments(applyInlineMark(p.tokenizeInline(parts[0]), linkMark(parts[1])))
						i += idx + 1
						continue
					} else if strings.HasPrefix(inner, "http://") ||
						strings.HasPrefix(inner, "https://") ||
						strings.HasPrefix(inner, "mailto:") {
						emit(textSegment{text: inner, marks: []any{linkMark(inner)}})
						i += idx + 1
						continue
					}
				}
			}

			// Code {{text}} -- checked before single-char marks since {{ starts with a single-char candidate
			if i < len(text)-3 && text[i:i+2] == "{{" {
				if endIdx := strings.Index(text[i+2:], "}}"); endIdx > 0 {
					emit(textSegment{
						text:  text[i+2 : i+2+endIdx],
						marks: []any{map[string]any{"type": "code"}},
					})
					i += endIdx + 4
					continue
				}
			}

			// Single-char marks with word-boundary checks
			matched := false
			for _, m := range singleCharMarks {
				if text[i] == m.delim {
					if content, end := trySingleCharMark(text, i, m.delim); end > 0 {
						emitSegments(applyInlineMark(p.tokenizeInline(content), m.mark))
						i = end
						matched = true
						break
					}
				}
			}
			if matched {
				continue
			}
		}

		current += string(text[i])
		i++
	}

	flush()
	return segments
}
