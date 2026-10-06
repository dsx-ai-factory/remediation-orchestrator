// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package stringutils

import (
	"testing"

	"golang.org/x/text/language"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func Test_ParseLanguage(t *testing.T) {
	testCases := []struct {
		input string
		want  language.Tag
	}{
		{
			input: "fr",
			want:  language.French,
		},
		{
			input: "en-US",
			want:  language.AmericanEnglish,
		},
		{
			input: "french",
			want:  language.English,
		},
		{
			input: "XY",
			want:  language.English,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.input, func(t *testing.T) {
			got := parseLanguage(tc.input)
			if got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func Test_StringifyTuple(t *testing.T) {
	tuple := starlark.Tuple{starlark.String("Hello World!"), starlark.Float(12.24), starlark.MakeInt(101)}

	strOutput := stringifyTuple(tuple)

	expectedOutput := "(Hello World!, 12.24, 101)"
	if strOutput != expectedOutput {
		t.Errorf("String outputs should have been: %s, but was %s", expectedOutput, strOutput)
	}
}

func Test_StringifyTuple_Recursive(t *testing.T) {
	tuple := starlark.Tuple{starlark.MakeInt(101), starlark.Tuple{starlark.MakeInt(202), starlark.Tuple{starlark.MakeInt(303)}}}

	strOutput := stringifyTuple(tuple)

	expectedOutput := "(101, (202, (303)))"
	if strOutput != expectedOutput {
		t.Errorf("String outputs should have been: %s, but was %s", expectedOutput, strOutput)
	}
}
