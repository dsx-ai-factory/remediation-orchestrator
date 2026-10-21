// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
