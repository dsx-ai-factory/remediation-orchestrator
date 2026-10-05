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
	"strings"
)

// pythonReservedKeywords contains all Python 3 reserved keywords
var pythonReservedKeywords = map[string]bool{
	"False":    true,
	"None":     true,
	"True":     true,
	"and":      true,
	"as":       true,
	"assert":   true,
	"async":    true,
	"await":    true,
	"break":    true,
	"class":    true,
	"continue": true,
	"def":      true,
	"del":      true,
	"elif":     true,
	"else":     true,
	"except":   true,
	"finally":  true,
	"for":      true,
	"from":     true,
	"global":   true,
	"if":       true,
	"import":   true,
	"in":       true,
	"is":       true,
	"lambda":   true,
	"nonlocal": true,
	"not":      true,
	"or":       true,
	"pass":     true,
	"raise":    true,
	"return":   true,
	"try":      true,
	"while":    true,
	"with":     true,
	"yield":    true,
}

// isLetter checks if a rune is an ASCII letter
func isLetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// isDigit checks if a rune is an ASCII digit
func isDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

// ValidateParamName checks if a parameter name is valid for Starlark/Python
func ValidateParamName(name string) error {
	// Check for empty name
	if name == "" {
		return fmt.Errorf("parameter name cannot be empty")
	}

	// Check against reserved keywords (case-insensitive for safety)
	lowerName := strings.ToLower(name)
	if pythonReservedKeywords[lowerName] {
		return fmt.Errorf("parameter name '%s' is a Python reserved keyword", name)
	}

	// Check that it starts with a letter or underscore
	firstChar := rune(name[0])
	if !isLetter(firstChar) && firstChar != '_' {
		return fmt.Errorf("parameter name '%s' must start with a letter or underscore", name)
	}

	// Check that it contains only valid characters (letters, numbers, underscores)
	for i, char := range name {
		if !isLetter(char) && !isDigit(char) && char != '_' {
			return fmt.Errorf("parameter name '%s' contains invalid character at position %d", name, i)
		}
	}

	return nil
}

// ValidateParams validates all parameter names in a slice
func ValidateParams(params []Param) error {
	for _, param := range params {
		if err := ValidateParamName(param.Name); err != nil {
			return fmt.Errorf("invalid parameter '%s': %w", param.Name, err)
		}
	}
	return nil
}

// Common alternatives to Python reserved keywords (for developer reference):
// - "from" → "start_time", "start", "begin"
// - "to" → "end_time", "end", "until"
// - "class" → "class_name", "kind", "category"
// - "type" → "resource_type", "kind", "variant"
// - "import" → "import_path", "module", "package"
// - "pass" → "password", "skip", "continue_on"
// - "return" → "result", "output", "response"
// - Boolean/None values → append "_value" (e.g., "true_value", "none_value")
