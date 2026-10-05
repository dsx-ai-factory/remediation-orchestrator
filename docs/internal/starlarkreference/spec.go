// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package starlarkreference

import (
	"regexp"
	"strings"
)

type SpecDocs struct {
	Symbols map[string]LanguageSymbol
	Methods map[string]map[string]LanguageSymbol
}

func ParseSpecDocs(data []byte) SpecDocs {
	docs := SpecDocs{
		Symbols: make(map[string]LanguageSymbol),
		Methods: make(map[string]map[string]LanguageSymbol),
	}

	sections := markdownSections(string(data))
	for heading, body := range sections {
		if heading == "True and False" {
			description := descriptionFromSection(body)
			docs.Symbols["True"] = languageConstant("True", "bool", description)
			docs.Symbols["False"] = languageConstant("False", "bool", description)
			continue
		}

		if typ, method, ok := strings.Cut(heading, "·"); ok {
			if docs.Methods[typ] == nil {
				docs.Methods[typ] = make(map[string]LanguageSymbol)
			}
			docs.Methods[typ][method] = languageMethod(method, signatureFromSection(method, body), descriptionFromSection(body))
			continue
		}

		if heading == "None" {
			docs.Symbols[heading] = languageConstant(heading, "NoneType", descriptionFromSection(body))
			continue
		}
		docs.Symbols[heading] = languageFunction(heading, signatureFromSection(heading, body), descriptionFromSection(body))
	}

	return docs
}

func markdownSections(markdown string) map[string]string {
	sections := make(map[string]string)
	lines := strings.Split(markdown, "\n")
	heading := ""
	body := strings.Builder{}

	flush := func() {
		if heading == "" {
			return
		}
		sections[heading] = strings.TrimSpace(body.String())
		body.Reset()
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "### ") {
			flush()
			heading = strings.TrimSpace(strings.TrimPrefix(line, "### "))
			continue
		}
		if heading != "" {
			body.WriteString(line)
			body.WriteByte('\n')
		}
	}
	flush()
	return sections
}

func signatureFromSection(name string, body string) string {
	codeSpan := regexp.MustCompile("`([^`]+)`")
	for _, match := range codeSpan.FindAllStringSubmatch(stripFencedCode(body), -1) {
		signature := match[1]
		if strings.Contains(signature, "(") && strings.Contains(signature, ")") {
			return normalizeSignature(signature)
		}
	}
	if signature := signatureFromFencedCode(name, body); signature != "" {
		return signature
	}
	return name + "(...)"
}

func signatureFromFencedCode(name string, body string) string {
	lines := strings.Split(body, "\n")
	inFence := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			continue
		}
		if !inFence || !strings.HasPrefix(line, name+"(") {
			continue
		}
		signature, _, _ := strings.Cut(line, "#")
		signature = strings.TrimSpace(signature)
		if signature != "" {
			return normalizeSignature(signature)
		}
	}
	return ""
}

func normalizeSignature(signature string) string {
	signature = strings.ReplaceAll(signature, "[, ", ", ")
	signature = strings.ReplaceAll(signature, "[", "")
	signature = strings.ReplaceAll(signature, "]", "")
	return signature
}

func descriptionFromSection(body string) string {
	for _, paragraph := range strings.Split(body, "\n\n") {
		paragraph = strings.TrimSpace(paragraph)
		if paragraph == "" || strings.HasPrefix(paragraph, "<a ") || strings.HasPrefix(paragraph, "```") {
			continue
		}
		return cleanMarkdownText(paragraph)
	}
	return "No description is available yet."
}

func cleanMarkdownText(text string) string {
	text = stripFencedCode(text)
	text = regexp.MustCompile("`([^`]+)`").ReplaceAllString(text, "$1")
	text = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`).ReplaceAllString(text, "$1")
	text = regexp.MustCompile(`<[^>]+>`).ReplaceAllString(text, "")
	text = strings.ReplaceAll(text, "&ndash;", "-")
	text = strings.ReplaceAll(text, "---", "-")
	text = strings.Join(strings.Fields(text), " ")
	return strings.TrimSpace(text)
}

func stripFencedCode(text string) string {
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	inFence := false
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if !inFence {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}
