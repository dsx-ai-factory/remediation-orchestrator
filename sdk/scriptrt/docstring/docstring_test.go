// Copyright 2019 The LUCI Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package docstring

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	t.Parallel()

	tests := []struct {
		doc      string
		expected Parsed
	}{
		{
			doc: `An ACL entry: assigns given role (or roles) to given individuals or groups.

  Specifying an empty ACL entry is allowed. It is ignored everywhere. Useful for
  things like:

      luci.project(...)

  Args:
    roles :   a single role (as acl.role) or a list of roles to assign,
        blah-blah multiline.

    groups: a single group name or a list of groups to assign the role to.
    stuff: line1
      line2
      line3
    users: a single user email or a list of emails to assign the role to.

    empty:

  Returns:
    string:result of the function.

  Note:
    blah-blah.

  Empty:
`,
			expected: Parsed{
				Description: strings.Join([]string{
					"An ACL entry: assigns given role (or roles) to given individuals or groups.",
					"",
					"Specifying an empty ACL entry is allowed. It is ignored everywhere. Useful for",
					"things like:",
					"",
					"    luci.project(...)",
				}, "\n"),
				Fields: []FieldsBlock{
					{
						Title: "Args",
						Fields: []Field{
							{"roles", "", "a single role (as acl.role) or a list of roles to assign, blah-blah multiline."},
							{"groups", "", "a single group name or a list of groups to assign the role to."},
							{"stuff", "", "line1 line2 line3"},
							{"users", "", "a single user email or a list of emails to assign the role to."},
							{"empty", "", ""},
						},
					},
				},
				Remarks: []RemarkBlock{
					{"Note", "blah-blah."},
					{"Empty", ""},
				},
				Returns: &ReturnBlock{
					"string", "result of the function.",
				},
			},
		},
		{
			doc: `A function to handle keyword arguments.

  Args:
    kwarg1: a keyword argument with a description.
    kwarg2: another keyword argument with more details.

  Kwargs:
    key1: description for key1,
    key2: description for key2, and more info.

  Returns:
    string:result of the function.
`,
			expected: Parsed{
				Description: `A function to handle keyword arguments.`,
				Fields: []FieldsBlock{
					{
						Title: "Args",
						Fields: []Field{
							{"kwarg1", "", "a keyword argument with a description."},
							{"kwarg2", "", "another keyword argument with more details."},
						},
					},
					{
						Title: "Kwargs",
						Fields: []Field{
							{"key1", "", "description for key1,"},
							{"key2", "", "description for key2, and more info."},
						},
					},
				},
				Returns: &ReturnBlock{
					"string", "result of the function.",
				},
			},
		},
		{
			doc: `A function to handle keyword arguments with types

  Args:
    arg1: int, a keyword argument with a description.
    kwarg2: another keyword argument with more details.

  Kwargs:
    key1: description for key1,
    key2: description for key2, and more info.

  Returns:
    string:result of the function.
`,
			expected: Parsed{
				Description: `A function to handle keyword arguments with types`,
				Fields: []FieldsBlock{
					{
						Title: "Args",
						Fields: []Field{
							{"arg1", "int", "a keyword argument with a description."},
							{"kwarg2", "", "another keyword argument with more details."},
						},
					},
					{
						Title: "Kwargs",
						Fields: []Field{
							{"key1", "", "description for key1,"},
							{"key2", "", "description for key2, and more info."},
						},
					},
				},
				Returns: &ReturnBlock{
					"string", "result of the function.",
				},
			},
		},
		{
			doc: `A func with a type with an underscore.

  Args:
    arg1: my_type, an argument.			
			`,
			expected: Parsed{
				Description: `A func with a type with an underscore.`,
				Fields: []FieldsBlock{
					{
						Title: "Args",
						Fields: []Field{
							{"arg1", "my_type", "an argument."},
						},
					},
				},
			},
		},
	}

	for _, tc := range tests {
		out := Parse(tc.doc)
		if !compareParsed(out, tc.expected) {
			t.Errorf("expected %v, got %v", tc.expected, out)
		}
	}
}

func TestNormalizedLines(t *testing.T) {
	t.Parallel()

	tests := []struct {
		doc      string
		expected []string
	}{
		{
			"  \n\n\t\t\n  ",
			nil,
		},
		{
			"  \n\n  Blah   \n\t\t\n  \n",
			[]string{"Blah"},
		},
		{
			`First paragraph,
		perhaps multiline.

		Second paragraph.

			Deeper indentation.

		Third paragraph.
		`,
			[]string{
				"First paragraph,",
				"perhaps multiline.",
				"",
				"Second paragraph.",
				"",
				"\tDeeper indentation.",
				"",
				"Third paragraph.",
			},
		},
	}

	for _, tc := range tests {
		actual := normalizedLines(tc.doc)
		if len(actual) != len(tc.expected) {
			t.Errorf("expected %v, got %v", tc.expected, actual)
		}
		for i, line := range actual {
			if line != tc.expected[i] {
				t.Errorf("for line %d, expected %v, got %v", i, tc.expected[i], line)
			}
		}
	}
}

func TestDeindent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		lines    []string
		expected []string
	}{
		{
			[]string{"  ", " \t\t  \t", ""},
			[]string{"", "", ""},
		},
		{
			[]string{"  ", "a  ", "b", "  "},
			[]string{"", "a  ", "b", ""},
		},
		{
			[]string{"   ", "", "  a", "  b", "    c"},
			[]string{"", "", "a", "b", "  c"},
		},
		{
			[]string{"\t\t", "", "\ta", "\tb", "\t\tc"},
			[]string{"", "", "a", "b", "\tc"},
		},
	}

	for _, tc := range tests {
		actual := deindent(tc.lines)
		if len(actual) != len(tc.expected) {
			t.Errorf("expected %v lines, got %v lines", len(tc.expected), len(actual))
		}
		for i, line := range actual {
			if line != tc.expected[i] {
				t.Errorf("for line %d, expected %v, got %v", i, tc.expected[i], line)
			}
		}
	}
}

func compareParsed(a, b Parsed) bool {
	if a.Description != b.Description {
		return false
	}

	if len(a.Fields) != len(b.Fields) {
		return false
	}
	for i := range a.Fields {
		if a.Fields[i].Title != b.Fields[i].Title {
			return false
		}
		if len(a.Fields[i].Fields) != len(b.Fields[i].Fields) {
			return false
		}
		for j := range a.Fields[i].Fields {
			if a.Fields[i].Fields[j].Name != b.Fields[i].Fields[j].Name ||
				a.Fields[i].Fields[j].Desc != b.Fields[i].Fields[j].Desc {
				return false
			}
		}
	}

	if len(a.Remarks) != len(b.Remarks) {
		return false
	}
	for i := range a.Remarks {
		if a.Remarks[i].Title != b.Remarks[i].Title || a.Remarks[i].Body != b.Remarks[i].Body {
			return false
		}
	}

	return true
}

func TestParseWithoutSummary(t *testing.T) {
	for _, doc := range []string{
		"\n    Returns:\n        string: result\n    ",
		"Returns:\n    string: result",
		"\n    Args:\n        node: string, node identifier.\n\n    Returns:\n        string: result\n    ",
	} {
		parsed := Parse(doc)
		if parsed.ReturnsType() != "string" {
			t.Errorf("Parse(%q) return type = %q", doc, parsed.ReturnsType())
		}
		if strings.Contains(doc, "Args:") && (len(parsed.Args()) != 1 || parsed.Args()[0].Name != "node") {
			t.Errorf("Parse(%q) args = %+v", doc, parsed.Args())
		}
	}
}
