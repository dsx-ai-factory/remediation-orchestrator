// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jql

import "fmt"

// Compile parses JQL and returns generic query
func Compile[T FieldSource](jql string, funcMap map[string]any) (Query[T], error) {
	yyErrorVerbose = true
	l := newLexer(jql)
	l.funcMap = funcMap
	p := yyNewParser()
	if p.Parse(l) == 0 {
		return Query[T]{l.query}, nil
	}
	return Query[T]{}, fmt.Errorf("%v", l.errors)
}
