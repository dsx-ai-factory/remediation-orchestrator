// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"regexp"
	"strings"
	"testing"
)

// starlarkChoices text-parses the CHOICES keys. Executing the Starlark would
// need the full script runtime.
func starlarkChoices(t *testing.T, template string) map[string]struct{} {
	t.Helper()
	_, block, found := strings.Cut(template, "CHOICES = {")
	if !found {
		t.Fatal("CHOICES block not found in classification_choices.star")
	}
	// Cut at the line-start closing brace so a "}" inside a value string does
	// not truncate the block.
	block, _, found = strings.Cut(block, "\n}")
	if !found {
		t.Fatal("CHOICES block is not closed")
	}
	keyRe := regexp.MustCompile(`(?m)^\s*"([A-Za-z0-9_]+)":`)
	choices := make(map[string]struct{})
	for _, m := range keyRe.FindAllStringSubmatch(block, -1) {
		choices[m[1]] = struct{}{}
	}
	if len(choices) == 0 {
		t.Fatal("no CHOICES keys parsed")
	}
	return choices
}

// TestTaxonomyParity pins the taxonomy's independent restatements to the Go
// constants, so drift fails here instead of rejecting a production write.
func TestTaxonomyParity(t *testing.T) {
	choices := starlarkChoices(t, readWorkflowTemplate(t, classificationChoicesPath))

	t.Run("starlark CHOICES equal the go taxonomy", func(t *testing.T) {
		if len(choices) != len(classificationCategoryOptions) {
			t.Errorf("CHOICES has %d entries, go taxonomy has %d", len(choices), len(classificationCategoryOptions))
		}
		for _, o := range classificationCategoryOptions {
			if _, ok := choices[o.Value]; !ok {
				t.Errorf("go category %q missing from starlark CHOICES", o.Value)
			}
		}
		for c := range choices {
			if !IsValidClassificationCategory(c) {
				t.Errorf("starlark choice %q missing from go taxonomy", c)
			}
		}
	})

	t.Run("regex rule categories are uppercase members of the taxonomy", func(t *testing.T) {
		// Subset, not equality: the rule table intentionally has no UNKNOWN
		// rule — an unmatched failure is unmatched, not classified UNKNOWN.
		for i, rule := range regexRules {
			if rule.category != strings.ToUpper(rule.category) {
				t.Errorf("rule %d category %q is not uppercase", i, rule.category)
			}
			if !IsValidClassificationCategory(rule.category) {
				t.Errorf("rule %d category %q is not in the taxonomy", i, rule.category)
			}
		}
	})
}
