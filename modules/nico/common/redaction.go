// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/iancoleman/strcase"
)

// Redactor matches normalized names without changing the names returned to callers.
// Its zero value leaves every field unchanged.
type Redactor struct {
	patterns []string
}

var (
	fieldRule     = regexp.MustCompile(`^(\*_|([a-zA-Z0-9_-]+\.)*)[a-zA-Z0-9_-]+$`)
	digitBoundary = regexp.MustCompile(`([0-9])([A-Z])`)
	nameWords     = regexp.MustCompile(`[a-zA-Z-]+`)
)

// NewRedactor accepts exact names and global *_suffix patterns.
func NewRedactor(fields []string) (Redactor, error) {
	var r Redactor
	for _, field := range fields {
		if !fieldRule.MatchString(field) {
			return Redactor{}, fmt.Errorf("invalid NICo redaction field %q", field)
		}
		r.patterns = append(r.patterns, normalizeName(field))
	}
	return r, nil
}

// Enabled reports whether any response fields can match.
func (r Redactor) Enabled() bool {
	return len(r.patterns) > 0
}

// Matches accepts a protobuf full name, REST schema name, or an empty type for untyped JSON.
func (r Redactor) Matches(owner, field string) bool {
	if !r.Enabled() {
		return false
	}
	// A slash in a map key is ordinary data, but path.Match treats it as a separator.
	name := strings.ReplaceAll(normalizeName(field), "/", ":")
	var full, short string
	if owner != "" {
		owner = normalizeName(owner)
		full = owner + "." + name
		short = owner[strings.LastIndex(owner, ".")+1:] + "." + name
	}
	for _, pattern := range r.patterns {
		// fieldRule excludes malformed patterns and limits wildcards to global rules.
		if matched, _ := path.Match(pattern, name); matched {
			return true
		}
		if pattern == full || pattern == short {
			return true
		}
	}
	return false
}

func normalizeName(s string) string {
	// Keep dots and digits intact. Only an uppercase letter starts a word after a digit.
	s = digitBoundary.ReplaceAllString(s, "${1}_${2}")
	return strings.ToLower(nameWords.ReplaceAllStringFunc(s, strcase.ToSnake))
}
