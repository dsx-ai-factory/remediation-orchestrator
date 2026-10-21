// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"fmt"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

const maxLineLength = 80

func indentString(level int) string {
	return strings.Repeat("    ", level) // 4 spaces per level
}

// formatStarlarkValue formats a Starlark value for display in the REPL.
func formatStarlarkValue(val starlark.Value, indentLevel int) string {
	return formatStarlarkValueRecursive(val, indentLevel)
}

// formatStarlarkValueRecursive is the internal recursive implementation.
func formatStarlarkValueRecursive(val starlark.Value, indentLevel int) string {
	if gs, ok := val.(fmt.GoStringer); ok {
		// Use GoStringer if available, but potentially apply indent if multi-line
		gsStr := gs.GoString()
		if strings.Contains(gsStr, "\n") {
			indent := indentString(indentLevel)
			lines := strings.Split(gsStr, "\n")
			for i := 1; i < len(lines); i++ {
				lines[i] = indent + lines[i] // Indent subsequent lines
			}
			return strings.Join(lines, "\n")
		}
		return gsStr
	}

	switch v := val.(type) {
	case starlark.String:
		// Strings need careful handling for wrapping and existing newlines/indentation
		// Pass indentLevel=0 initially as the string's internal content shouldn't be indented
		// based on the *outer* structure's indent level immediately. Wrapping will add indent.
		return formatString(string(v), indentLevel)
	case starlark.Int, starlark.Float, starlark.Bool:
		return v.String()
	case *starlark.List:
		return formatList(v, indentLevel)
	case starlark.Tuple:
		return formatTuple(v, indentLevel)
	case *starlark.Dict:
		return formatDictWithIndent(v, indentLevel)
	case *starlarkstruct.Struct:
		return formatStructWithIndent(v, indentLevel)
	case *wrappedStarStruct:
		return formatWrappedStarStructIdent(v, indentLevel)
	case starlark.NoneType:
		return "None"
	default:
		// Generic fallback for unknown types
		return fmt.Sprintf("<%s: %s>", val.Type(), val.String())
	}
}

// formatString handles multi-line strings and word wrapping.
// It now takes the *current* indent level of its container.
func formatString(s string, indentLevel int) string {
	var sb strings.Builder
	parentIndent := indentString(indentLevel) // Indent for lines added by wrapping
	lines := strings.Split(s, "\n")

	for i, line := range lines {
		if i > 0 {
			sb.WriteString("\n") // Preserve original newline
			// Don't add parentIndent here, preserve original relative indentation
		}

		// Preserve leading whitespace on the original line
		leadingWhitespace := ""
		trimmedLine := strings.TrimLeft(line, " \t")
		if len(line) > len(trimmedLine) {
			leadingWhitespace = line[:len(line)-len(trimmedLine)]
		}
		sb.WriteString(leadingWhitespace) // Write original leading whitespace

		// Apply word wrapping relative to the current level + leading whitespace
		currentLineContent := strings.Builder{}
		currentLineLength := len(leadingWhitespace) // Start length is the preserved indent
		words := strings.Fields(trimmedLine)

		for j, word := range words {
			wordLen := len(word)
			// Need space before word? (Not the first word on the line)
			spaceNeeded := 0
			if j > 0 {
				spaceNeeded = 1
			}

			// If word doesn't fit, write current line, start new wrapped line
			if currentLineLength > len(leadingWhitespace) && currentLineLength+spaceNeeded+wordLen > maxLineLength {
				sb.WriteString(currentLineContent.String()) // Write accumulated words for the line
				sb.WriteString("\n")                        // Start new wrapped line
				sb.WriteString(parentIndent)                // Add indent for the *wrapped* line
				sb.WriteString(leadingWhitespace)           // Re-add original leading whitespace
				currentLineContent.Reset()
				currentLineLength = len(parentIndent) + len(leadingWhitespace)
				spaceNeeded = 0 // No space needed at start of newly wrapped line
			}

			// Add space if needed
			if spaceNeeded > 0 {
				currentLineContent.WriteString(" ")
				currentLineLength++
			}

			// Add word
			currentLineContent.WriteString(word)
			currentLineLength += wordLen
		}
		sb.WriteString(currentLineContent.String()) // Write any remaining content for the original line
	}

	return sb.String()
}

func formatList(list *starlark.List, indentLevel int) string {
	var sb strings.Builder
	parentIndent := indentString(indentLevel)
	childIndent := indentString(indentLevel + 1)
	numItems := list.Len()

	// Estimate single-line length and check for internal newlines
	singleLineLen := 2 // for '[]'
	formattedItems := make([]string, numItems)
	canBeSingleLine := true
	for i := 0; i < numItems; i++ {
		item := list.Index(i)
		itemStr := formatStarlarkValueRecursive(item, 0) // Format flat first
		formattedItems[i] = itemStr
		singleLineLen += len(itemStr)
		if i > 0 {
			singleLineLen += 2 // for ", "
		}
		if strings.Contains(itemStr, "\n") {
			canBeSingleLine = false
		}
	}

	// Decide whether to use multi-line formatting
	useMultiLine := numItems > 5 || singleLineLen > maxLineLength || !canBeSingleLine

	if useMultiLine {
		sb.WriteString("[")
		for i := 0; i < numItems; i++ {
			sb.WriteString("\n")
			sb.WriteString(childIndent)
			// Re-format item with proper indent for potential multi-line children
			itemStr := formatStarlarkValueRecursive(list.Index(i), indentLevel+1)
			sb.WriteString(itemStr)
			if i < numItems-1 {
				sb.WriteString(",")
			}
		}
		sb.WriteString("\n")
		sb.WriteString(parentIndent)
		sb.WriteString("]")
	} else {
		sb.WriteString("[")
		for i, itemStr := range formattedItems {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(itemStr)
		}
		sb.WriteString("]")
	}

	return sb.String()
}

func formatTuple(tuple starlark.Tuple, indentLevel int) string {
	var sb strings.Builder
	parentIndent := indentString(indentLevel)
	childIndent := indentString(indentLevel + 1)
	numItems := len(tuple)

	// Estimate single-line length and check for internal newlines
	singleLineLen := 2 // for '()'
	formattedItems := make([]string, numItems)
	canBeSingleLine := true
	for i, item := range tuple {
		itemStr := formatStarlarkValueRecursive(item, 0) // Format flat first
		formattedItems[i] = itemStr
		singleLineLen += len(itemStr)
		if i > 0 {
			singleLineLen += 2 // for ", "
		}
		if strings.Contains(itemStr, "\n") {
			canBeSingleLine = false
		}
	}
	// Single-element tuples need a trailing comma: (x,)
	if numItems == 1 {
		singleLineLen += 1
	}

	// Decide whether to use multi-line formatting
	useMultiLine := numItems > 5 || singleLineLen > maxLineLength || !canBeSingleLine

	if useMultiLine {
		sb.WriteString("(")
		for _, item := range tuple {
			sb.WriteString("\n")
			sb.WriteString(childIndent)
			// Re-format item with proper indent for potential multi-line children
			itemStr := formatStarlarkValueRecursive(item, indentLevel+1)
			sb.WriteString(itemStr)
			sb.WriteString(",") // Tuples always have commas in multi-line
		}
		sb.WriteString("\n")
		sb.WriteString(parentIndent)
		sb.WriteString(")")
	} else {
		sb.WriteString("(")
		for i, itemStr := range formattedItems {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(itemStr)
		}
		// Add trailing comma for single-element tuple
		if numItems == 1 {
			sb.WriteString(",")
		}
		sb.WriteString(")")
	}

	return sb.String()
}

func formatDict(dict *starlark.Dict) string {
	return formatDictWithIndent(dict, 0)
}

// formatDictWithIndent formats dictionaries, potentially multi-line.
func formatDictWithIndent(dict *starlark.Dict, indentLevel int) string {
	var sb strings.Builder
	parentIndent := indentString(indentLevel)
	childIndent := indentString(indentLevel + 1)
	items := dict.Items()

	// Sort items by key string representation for deterministic output
	sort.Slice(items, func(i, j int) bool {
		return items[i][0].String() < items[j][0].String()
	})

	// Estimate single-line length (simple heuristic)
	singleLineLen := 2 // for '{}'
	formattedItems := make([]string, len(items))
	canBeSingleLine := true
	for i, item := range items {
		keyStr := formatStarlarkValueRecursive(item[0], 0)   // Format flat first
		valueStr := formatStarlarkValueRecursive(item[1], 0) // Format flat first
		pairStr := keyStr + ": " + valueStr
		formattedItems[i] = pairStr
		singleLineLen += len(pairStr)
		if i > 0 {
			singleLineLen += 2 // for ", "
		}
		// If any value contains a newline, force multi-line
		if strings.Contains(valueStr, "\n") || strings.Contains(keyStr, "\n") {
			canBeSingleLine = false
		}
	}

	// Decide whether to use multi-line formatting
	useMultiLine := len(items) > 3 || singleLineLen > maxLineLength || !canBeSingleLine || indentLevel > 2 // Force newline if deeply nested

	if useMultiLine {
		sb.WriteString("{")
		for i, item := range items {
			sb.WriteString("\n")
			sb.WriteString(childIndent)
			// Re-format key/value with proper indent for potential multi-line children
			keyStr := formatStarlarkValueRecursive(item[0], indentLevel+1)
			valueStr := formatStarlarkValueRecursive(item[1], indentLevel+1)
			sb.WriteString(keyStr)
			sb.WriteString(": ")
			sb.WriteString(valueStr)
			if i < len(items)-1 {
				sb.WriteString(",")
			}
		}
		sb.WriteString("\n")
		sb.WriteString(parentIndent)
		sb.WriteString("}")
	} else {
		sb.WriteString("{")
		if len(items) > 0 { // Add space only if content exists
			sb.WriteString(" ")
		}
		for i, pairStr := range formattedItems {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(pairStr)
		}
		if len(items) > 0 { // Add space only if content exists
			sb.WriteString(" ")
		}
		sb.WriteString("}")
	}

	return sb.String()
}

func formatStruct(s *starlarkstruct.Struct) string {
	return formatStructWithIndent(s, 0)
}

// formatStructWithIndent always formats structs multi-line.
func formatStructWithIndent(s *starlarkstruct.Struct, indentLevel int) string {
	var sb strings.Builder
	parentIndent := indentString(indentLevel)
	childIndent := indentString(indentLevel + 1)
	keys := s.AttrNames()

	// Sort keys for deterministic output
	sort.Strings(keys)

	// Structs are always multi-line for readability
	sb.WriteString("struct{")
	for i, key := range keys {
		sb.WriteString("\n")
		sb.WriteString(childIndent)
		val, _ := s.Attr(key)
		// Format key as a simple string, value recursively with indent
		keyStr := key // struct keys are plain strings
		valStr := formatStarlarkValueRecursive(val, indentLevel+1)
		sb.WriteString(keyStr)
		sb.WriteString(": ")
		sb.WriteString(valStr)
		if i < len(keys)-1 {
			sb.WriteString(",")
		}
	}
	sb.WriteString("\n")
	sb.WriteString(parentIndent)
	sb.WriteString("}")
	return sb.String()
}

func formatWrappedStartStruct(s *wrappedStarStruct) string {
	return formatWrappedStarStructIdent(s, 0)
}

// formatWrappedStarStructIdent always formats wrapped structs multi-line.
func formatWrappedStarStructIdent(s *wrappedStarStruct, indentLevel int) string {
	var sb strings.Builder
	parentIndent := indentString(indentLevel)
	childIndent := indentString(indentLevel + 1)
	names := s.AttrNames()

	// Sort names for deterministic output
	sort.Strings(names)

	// Wrapped structs are always multi-line for readability
	sb.WriteString(s.starType) // Use the specific type name
	sb.WriteString("{")
	for i, name := range names {
		sb.WriteString("\n")
		sb.WriteString(childIndent)

		val, err := s.Attr(name)
		var valStr string
		if err != nil {
			valStr = fmt.Sprintf("<error: %v>", err)
		} else if val == nil {
			valStr = "None" // Represent nil attribute access potentially? Or error?
		} else {
			valStr = formatStarlarkValueRecursive(val, indentLevel+1) // Format value recursively
		}

		if valStr == "" {
			valStr = `""` // Ensure empty strings are quoted if they reach here
		}

		keyStr := name // Attr names are plain strings
		sb.WriteString(keyStr)
		sb.WriteString(": ")
		sb.WriteString(valStr)

		if i < len(names)-1 {
			sb.WriteString(",")
		}
	}

	sb.WriteString("\n") // Newline before closing brace
	sb.WriteString(parentIndent)
	sb.WriteString("}")
	return sb.String()
}
