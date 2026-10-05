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
	"errors"
	"fmt"
	"slices"
	"strings"
)

type adfMark struct {
	Type  string
	Attrs map[string]string
}

type adfNode struct {
	Type    string
	Content []adfNode
	Version int
	Text    string
	Marks   []adfMark
	Attrs   map[string]string
}

func adfField[T any](node map[string]any, name string, defaultVal T) T {
	if v, ok := node[name]; ok {
		if t, ok := v.(T); ok {
			return t
		}
		switch any(defaultVal).(type) {
		case int:
			if t, ok := v.(float64); ok {
				return any(int(t)).(T)
			}
		}
	}
	return defaultVal
}

func ADFToWikiMarkup(doc map[string]any) (string, error) {
	// see: https://confluence.atlassian.com/display/CONF50/Confluence+Wiki+Markup
	// https://developer.atlassian.com/cloud/jira/platform/apis/document/structure/

	inline := []string{
		"date",
		"emoji",
		"hardBreak",
		"inlineCard",
		"mention",
		"status",
		"text",
		"mediaInline",
		"listItem",
		"tableHeader",
		"tableCell",
	}

	if t, ok := doc["type"]; !ok || t != "doc" {
		return "", errors.New("not an ADF doc")
	}

	var process func(node map[string]any) string
	processContents := func(node map[string]any) []string {
		var lines []string
		for _, c := range adfField[[]any](node, "content", nil) {
			if subnode, ok := c.(map[string]any); ok {
				lines = append(lines, process(subnode))
			}
		}
		if len(lines) > 0 && !slices.Contains(inline, adfField(node, "type", "")) {
			lines = append(lines, "\n\n")
		}
		return lines
	}

	process = func(node map[string]any) string {
		switch adfField(node, "type", "") {
		case "doc", "paragraph":

		case "text":
			marks := adfField[[]any](node, "marks", nil)
			text := adfField(node, "text", "")
			for _, el := range marks {
				mark, ok := el.(map[string]any)
				if !ok {
					continue
				}
				switch adfField(mark, "type", "") {
				case "code":
					text = fmt.Sprintf("{{%s}}", text)
				case "em":
					text = fmt.Sprintf("_%s_", text)
				case "link":
					attrs := adfField[map[string]any](mark, "attrs", nil)
					href := adfField(attrs, "href", "")
					text = fmt.Sprintf("[%s|%s]", text, href)
				case "strike":
					text = fmt.Sprintf("-%s-", text)
				case "strong":
					text = fmt.Sprintf("*%s*", text)
				case "underline":
					text = fmt.Sprintf("+%s+", text)
				case "subsup":
					attrs := adfField[map[string]any](mark, "attrs", nil)
					subsup := adfField(attrs, "type", "sup")
					switch subsup {
					case "sub":
						text = fmt.Sprintf("~%s~", text)
					case "sup":
						text = fmt.Sprintf("^%s^", text)
					}
				case "textColor":
					attrs := adfField[map[string]any](mark, "attrs", nil)
					color := adfField(attrs, "color", "")
					if color != "" {
						text = fmt.Sprintf("{color:%s}%s{color}", color, text)
					}
				}
			}
			return text
		case "heading":
			attrs := adfField[map[string]any](node, "attrs", nil)
			level := adfField(attrs, "level", 1)
			return fmt.Sprintf("h%d. %s", level, strings.Join(processContents(node), ""))
		case "hardBreak":
			return "\n"
		case "inlineCard", "blockCard", "embedCard":
			attrs := adfField[map[string]any](node, "attrs", nil)
			href := adfField(attrs, "href", "")
			return fmt.Sprintf("[%s|%s]", href, href)
		case "blockquote":
			return "{quote}" + strings.TrimSpace(strings.ReplaceAll(strings.Join(processContents(node), ""), "{quote}", "\\{quote}")) + "{quote}\n\n"
		case "bulletList":
			var sb strings.Builder
			for _, s := range processContents(node) {
				s = strings.TrimSpace(s)
				if s == "" {
					continue
				}
				sb.WriteString("* " + strings.ReplaceAll(s, "\n", "\\\n") + "\n")
			}
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			return sb.String()
		case "orderedList":
			attrs := adfField[map[string]any](node, "attrs", nil)
			start := adfField(attrs, "order", 1)
			var sb strings.Builder
			counter := start
			for _, s := range processContents(node) {
				s = strings.TrimSpace(s)
				if s == "" {
					continue
				}
				sb.WriteString(fmt.Sprintf("# %s\n", strings.ReplaceAll(s, "\n", "\\\n")))
				counter++
			}
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			return sb.String()
		case "codeBlock":
			attrs := adfField[map[string]any](node, "attrs", nil)
			language := adfField(attrs, "language", "")
			tagopen := "{noformat}"
			tagclosed := "{noformat}"
			if language != "" {
				tagopen = fmt.Sprintf("{code:%s}", language)
				tagclosed = "{code}"
			}

			return tagopen + strings.TrimSpace(strings.ReplaceAll(strings.Join(processContents(node), ""), tagclosed, "\\"+tagclosed)) + tagclosed + "\n\n"
		case "table":
			return strings.TrimSpace(strings.Join(processContents(node), "")) + "\n\n"
		case "tableRow":
			var sb strings.Builder
			var lastType string
			for _, c := range adfField[[]any](node, "content", nil) {
				if subnode, ok := c.(map[string]any); ok {
					lastType = adfField(subnode, "type", "")
					sb.WriteString(strings.TrimSpace(process(subnode)))
				}
			}
			if sb.Len() > 0 {
				if lastType == "tableHeader" {
					sb.WriteString("||")
				} else {
					sb.WriteString("|")
				}
				sb.WriteString("\n")
			}
			return sb.String()
		case "tableHeader":
			return "||" + strings.TrimSpace(strings.ReplaceAll(strings.TrimSpace(strings.Join(processContents(node), "")), "||", "\\||"))
		case "tableCell":
			return "|" + strings.TrimSpace(strings.ReplaceAll(strings.TrimSpace(strings.Join(processContents(node), "")), "|", "\\|"))
		case "rule":
			return "----"
		case "media":
			attrs := adfField[map[string]any](node, "attrs", nil)
			id := adfField(attrs, "id", "")
			if id != "" {
				mediaType := adfField(attrs, "type", "")
				mimeType := adfField(attrs, "mimeType", "")
				if mediaType == "image" || strings.HasPrefix(mimeType, "image/") {
					return fmt.Sprintf("!%s!", id)
				}
				return fmt.Sprintf("[%s|%s]", id, id)
			}
			return ""
		case "panel":
			attrs := adfField[map[string]any](node, "attrs", nil)
			panelType := adfField(attrs, "panelType", "info")
			macro := panelType
			if macro == "success" {
				macro = "tip"
			}
			inner := strings.TrimSpace(strings.Join(processContents(node), ""))
			return fmt.Sprintf("{%s}%s{%s}\n\n", macro, inner, macro)
		case "expand":
			attrs := adfField[map[string]any](node, "attrs", nil)
			title := adfField(attrs, "title", "")
			inner := strings.TrimSpace(strings.Join(processContents(node), ""))
			return fmt.Sprintf("{expand:%s}%s{expand}\n\n", title, inner)
		case "mediaSingle":
			// mediaSingle wraps a media node; process its content to render the media link.
		}

		return strings.Join(processContents(node), "")
	}

	return strings.TrimSpace(process(doc)), nil
}
