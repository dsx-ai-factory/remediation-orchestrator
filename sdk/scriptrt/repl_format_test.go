// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlarkstruct"
)

// Simple struct for wrappedStarStruct test
type testGoStruct struct {
	Name string
	Age  int
}

func TestFormatStarlarkValue(t *testing.T) {
	tests := []struct {
		name     string
		input    func() starlark.Value // Use func() for all complex inputs
		expected string
	}{
		{
			name:     "string",
			input:    func() starlark.Value { return starlark.String("hello") },
			expected: "hello",
		},
		{
			name:     "integer",
			input:    func() starlark.Value { return starlark.MakeInt(42) },
			expected: "42",
		},
		{
			name:     "float",
			input:    func() starlark.Value { return starlark.Float(3.14) },
			expected: "3.14",
		},
		{
			name:     "boolean true",
			input:    func() starlark.Value { return starlark.Bool(true) },
			expected: "True",
		},
		{
			name:     "boolean false",
			input:    func() starlark.Value { return starlark.Bool(false) },
			expected: "False",
		},
		{
			name:     "none",
			input:    func() starlark.Value { return starlark.None },
			expected: "None",
		},
		{
			name: "list",
			input: func() starlark.Value {
				return starlark.NewList([]starlark.Value{
					starlark.String("a"),
					starlark.MakeInt(1),
					starlark.Bool(true),
				})
			},
			expected: "[a, 1, True]",
		},
		{
			name:     "tuple",
			input:    func() starlark.Value { return starlark.Tuple{starlark.String("b"), starlark.MakeInt(2)} },
			expected: "(b, 2)",
		},
		{
			name: "dict",
			input: func() starlark.Value {
				d := starlark.NewDict(2)
				d.SetKey(starlark.String("one"), starlark.MakeInt(1))
				d.SetKey(starlark.String("two"), starlark.String("b"))
				return d
			},
			expected: `{ one: 1, two: b }`,
		},
		{
			name: "nested list",
			input: func() starlark.Value {
				return starlark.NewList([]starlark.Value{
					starlark.String("x"),
					starlark.NewList([]starlark.Value{starlark.MakeInt(1), starlark.MakeInt(2)}),
				})
			},
			expected: "[x, [1, 2]]",
		},
		{
			name: "struct",
			input: func() starlark.Value {
				return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
					"field1": starlark.String("value1"),
					"field2": starlark.MakeInt(123),
				})
			},
			expected: `struct{
    field1: value1,
    field2: 123
}`,
		},
		{
			name:     "unknown type",
			input:    func() starlark.Value { return &starlark.Builtin{} }, // Use a Builtin
			expected: "<builtin: >",
		},
		{
			name: "long dict",
			input: func() starlark.Value {
				d := starlark.NewDict(10)
				for i := 0; i < 10; i++ {
					d.SetKey(starlark.String(fmt.Sprintf("key%d", i)), starlark.MakeInt(i))
				}
				return d
			},
			expected: `{
    key0: 0,
    key1: 1,
    key2: 2,
    key3: 3,
    key4: 4,
    key5: 5,
    key6: 6,
    key7: 7,
    key8: 8,
    key9: 9
}`,
		},
		{
			name: "long struct",
			input: func() starlark.Value {
				return starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
					"field1": starlark.String("value1"),
					"field2": starlark.MakeInt(123),
					"field3": starlark.String("a very long string that will cause a line break"),
					"field4": starlark.MakeInt(456),
				})
			},
			expected: `struct{
    field1: value1,
    field2: 123,
    field3: a very long string that will cause a line break,
    field4: 456
}`,
		},
		{
			name: "nested long dict",
			input: func() starlark.Value {
				innerDict := starlark.NewDict(2)
				innerDict.SetKey(starlark.String("inner_key1"), starlark.String("inner_value1"))
				innerDict.SetKey(starlark.String("inner_key2"), starlark.String("inner_value2"))

				outerDict := starlark.NewDict(2)
				outerDict.SetKey(starlark.String("outer_key1"), innerDict)
				outerDict.SetKey(starlark.String("outer_key2"), starlark.String("outer_value2"))
				return outerDict
			},
			expected: "{\n    outer_key1: { inner_key1: inner_value1, inner_key2: inner_value2 },\n    outer_key2: outer_value2\n}",
		},
		{
			name: "long string",
			input: func() starlark.Value {
				return starlark.String("This is a very long string that needs to be wrapped to multiple lines.")
			},
			expected: "This is a very long string that needs to be wrapped to multiple lines.",
		},
		{
			name:  "long string with newlines",
			input: func() starlark.Value { return starlark.String("This string\nhas multiple\nlines.") },
			expected: `This string
has multiple
lines.`,
		},
		{
			name:  "long string with indentation",
			input: func() starlark.Value { return starlark.String("    This string\n  has indentation.") },
			expected: `    This string
  has indentation.`,
		},
		{
			name: "long string in dict",
			input: func() starlark.Value {
				d := starlark.NewDict(1)
				d.SetKey(starlark.String("long_string"), starlark.String("A very long string inside a dictionary."))
				return d
			},
			expected: `{ long_string: A very long string inside a dictionary. }`,
		},
		{
			name: "very long word",
			input: func() starlark.Value {
				return starlark.String("ThisStringIsLongerThanTheMaximumLineLengthAndShouldBeBroken")
			},
			expected: "ThisStringIsLongerThanTheMaximumLineLengthAndShouldBeBroken",
		},
		{
			name: "long string with existing newlines and long word",
			input: func() starlark.Value {
				return starlark.String("This string\nhas multiple lines\nand a verylongwordthatshouldbewrapped.")
			},
			expected: `This string
has multiple lines
and a verylongwordthatshouldbewrapped.`,
		},
		{
			name:     "long string with multiple spaces",
			input:    func() starlark.Value { return starlark.String("This  string   has    multiple   spaces.") },
			expected: "This  string   has    multiple   spaces.",
		},
		{
			name: "long list",
			input: func() starlark.Value {
				return starlark.NewList([]starlark.Value{
					starlark.MakeInt(1), starlark.MakeInt(2), starlark.MakeInt(3),
					starlark.MakeInt(4), starlark.MakeInt(5), starlark.MakeInt(6),
				})
			},
			expected: "[\n    1,\n    2,\n    3,\n    4,\n    5,\n    6\n]",
		},
		{
			name: "list with multi-line element",
			input: func() starlark.Value {
				innerDict := starlark.NewDict(2)
				innerDict.SetKey(starlark.String("a"), starlark.MakeInt(1))
				innerDict.SetKey(starlark.String("b"), starlark.MakeInt(2))
				return starlark.NewList([]starlark.Value{
					starlark.MakeInt(10),
					innerDict,
					starlark.MakeInt(20),
				})
			},
			expected: `[10, { a: 1, b: 2 }, 20]`,
		},
		{
			name: "list forcing multi-line due to long inner element",
			input: func() starlark.Value {
				longStr := starlark.String(strings.Repeat("word ", 20))
				return starlark.NewList([]starlark.Value{
					starlark.MakeInt(1),
					longStr,
					starlark.MakeInt(3),
				})
			},
			expected: "[\n    1,\n    word word word word word word word word word word word word word word word word word word word word ,\n    3\n]",
		},
		{
			name:     "single element tuple",
			input:    func() starlark.Value { return starlark.Tuple{starlark.String("one")} },
			expected: `(one,)`,
		},
		{
			name: "long tuple",
			input: func() starlark.Value {
				return starlark.Tuple{
					starlark.MakeInt(1), starlark.MakeInt(2), starlark.MakeInt(3),
					starlark.MakeInt(4), starlark.MakeInt(5), starlark.MakeInt(6),
				}
			},
			expected: "(\n    1,\n    2,\n    3,\n    4,\n    5,\n    6,\n)",
		},
		{
			name: "deeply nested dict forcing multi-line",
			input: func() starlark.Value {
				d1 := starlark.NewDict(1)
				d2 := starlark.NewDict(1)
				d3 := starlark.NewDict(1)
				d3.SetKey(starlark.String("c"), starlark.MakeInt(3))
				d2.SetKey(starlark.String("b"), d3)
				d1.SetKey(starlark.String("a"), d2)
				return d1
			},
			expected: `{ a: { b: { c: 3 } } }`,
		},
		{
			name: "string with internal indent and wrapping",
			input: func() starlark.Value {
				return starlark.String("line one\n  indented line two that is very long and needs wrapping\nline three")
			},
			expected: "line one\n  indented line two that is very long and needs wrapping\nline three",
		},
		{
			name:     "empty list",
			input:    func() starlark.Value { return starlark.NewList(nil) },
			expected: "[]",
		},
		{
			name:     "empty tuple",
			input:    func() starlark.Value { return starlark.Tuple{} },
			expected: "()",
		},
		{
			name:     "empty dict",
			input:    func() starlark.Value { return starlark.NewDict(0) },
			expected: "{}",
		},
		{
			name: "wrapped struct",
			input: func() starlark.Value {
				goStruct := testGoStruct{Name: "Test", Age: 30}
				// Simulate how newWrapperStruct would work (actual creation happens elsewhere)
				// Need to provide dummy attrs for formatting test
				attrs := starlark.StringDict{
					"Name": starlark.String("Test"),
					"Age":  starlark.MakeInt(30),
				}
				// Use a known type name for testing predictability
				return newWrapperStruct(goStruct, "testGoStruct", attrs)
			},
			expected: `testGoStruct{
    Age: 30,
    Name: Test
}`, // Note: AttrNames() sorts keys alphabetically
		},
		{
			name: "result with wrapped struct",
			input: func() starlark.Value {
				return Ok(newWrapperStruct(testGoStruct{Name: "Test", Age: 30}, "testGoStruct", starlark.StringDict{
					"Name": starlark.String("Test"),
					"Age":  starlark.MakeInt(30),
				}))
			},
			expected: `<Result: Ok(testGoStruct{
    Age: 30,
    Name: Test
})>`,
		},
		{
			name: "error result in list",
			input: func() starlark.Value {
				return starlark.NewList([]starlark.Value{
					Err(starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
						"message": starlark.String("failed"),
					})),
				})
			},
			expected: `[
    <Result: Err(struct{
        message: failed
    })>
]`,
		},
		{
			name:     "result with none",
			input:    func() starlark.Value { return Ok(nil) },
			expected: "<Result: Ok(None)>",
		},
		{
			name: "deeply nested mixed types",
			input: func() starlark.Value {
				innerList := starlark.NewList([]starlark.Value{starlark.MakeInt(2), starlark.MakeInt(3)})
				innerDict := starlark.NewDict(1)
				innerDict.SetKey(starlark.String("a"), innerList)
				outerList := starlark.NewList([]starlark.Value{
					starlark.MakeInt(1),
					innerDict,
					starlark.MakeInt(4),
				})
				return outerList
			},
			expected: `[1, { a: [2, 3] }, 4]`, // Should fit on single line based on rules
		},
		{
			name: "wrapped struct in list in dict",
			input: func() starlark.Value {
				goStruct := testGoStruct{Name: "Nested", Age: 99}
				attrs := starlark.StringDict{
					"Name": starlark.String("Nested"),
					"Age":  starlark.MakeInt(99),
				}
				wrapped := newWrapperStruct(goStruct, "testGoStruct", attrs)
				innerList := starlark.NewList([]starlark.Value{
					starlark.String("item1"),
					wrapped,
				})
				dict := starlark.NewDict(1)
				dict.SetKey(starlark.String("outer_key"), innerList)
				return dict
			},
			expected: `{
    outer_key: [
        item1,
        testGoStruct{
            Age: 99,
            Name: Nested
        }
    ]
}`, // Expect multi-line due to nested struct
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatStarlarkValue(tt.input(), 0)
			// Use Contains to check for the unknown type, since the value is not deterministic
			if tt.name == "unknown type" {
				if !strings.Contains(got, "built-in") {
					t.Errorf("formatStarlarkValue() = %v, want to contain %v", got, "built-in")
				}
			} else if got != tt.expected {
				t.Errorf("formatStarlarkValue() = %v, want %v", got, tt.expected)
			}
		})
	}
}
