// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package pgxutil

import (
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ColumnFilter expresses a reusable filtering strategy for a single database
// column (e.g. exact match, substring, prefix). Construct one at the input
// boundary where validation errors can surface, then pass it into query code.
//
// The query builder chooses column and paramName when calling SQLCondition, so
// the same ColumnFilter can be applied to different columns or queries without
// the caller knowing anything about SQL parameter naming.
type ColumnFilter interface {
	// SQLCondition returns a SQL condition fragment and the named args to bind.
	// The condition should be non-empty and suitable to add to a WHERE clause,
	// and follow with things like OR or AND.
	SQLCondition(column, paramName string) (string, pgx.NamedArgs)

	// Matches returns whether value satisfies the filter in memory, using the
	// same semantics as the SQL condition.
	Matches(value string) bool
}

// MatchAnyExact returns a ColumnFilter that matches any of the given values exactly (case-sensitive).
func MatchAnyExact(values ...string) ColumnFilter {
	return columnFilterFunc{
		sqlFn: func(column, paramName string) (string, pgx.NamedArgs) {
			if len(values) == 1 {
				return column + " = @" + paramName, pgx.NamedArgs{paramName: values[0]}
			}
			return column + " = ANY(@" + paramName + ")", pgx.NamedArgs{paramName: values}
		},
		matchFn: func(value string) bool {
			return slices.Contains(values, value)
		},
	}
}

// MatchAnySubstring returns a ColumnFilter that matches values containing any
// of the given substrings (case-insensitive).
func MatchAnySubstring(substrings ...string) ColumnFilter {
	return columnFilterFunc{
		sqlFn: func(column, paramName string) (string, pgx.NamedArgs) {
			patterns := make([]string, len(substrings))
			for i, s := range substrings {
				patterns[i] = "%" + s + "%"
			}
			if len(patterns) == 1 {
				return column + " ILIKE @" + paramName, pgx.NamedArgs{paramName: patterns[0]}
			}
			return column + " ILIKE ANY(@" + paramName + ")", pgx.NamedArgs{paramName: patterns}
		},
		matchFn: func(value string) bool {
			valueLower := strings.ToLower(value)
			for _, s := range substrings {
				if strings.Contains(valueLower, strings.ToLower(s)) {
					return true
				}
			}
			return false
		},
	}
}

// MatchPrefix returns a ColumnFilter that matches values starting with the
// given prefix (case-insensitive).
func MatchPrefix(prefix string) ColumnFilter {
	return columnFilterFunc{
		sqlFn: func(column, paramName string) (string, pgx.NamedArgs) {
			return column + " ILIKE @" + paramName, pgx.NamedArgs{paramName: prefix + "%"}
		},
		matchFn: func(value string) bool {
			return strings.HasPrefix(strings.ToLower(value), strings.ToLower(prefix))
		},
	}
}

// columnFilterFunc adapts a pair of functions into a ColumnFilter.
type columnFilterFunc struct {
	sqlFn   func(column, paramName string) (string, pgx.NamedArgs)
	matchFn func(value string) bool
}

func (f columnFilterFunc) SQLCondition(column, paramName string) (string, pgx.NamedArgs) {
	return f.sqlFn(column, paramName)
}

func (f columnFilterFunc) Matches(value string) bool {
	return f.matchFn(value)
}

func (f columnFilterFunc) MarshalJSON() ([]byte, error) {
	// If you pass one of these filters through temporal it will get serialized
	// into `{}` and not filter anything. We could retain the original query
	// string to support JSON properly, but since it's not currently needed just
	// raise a loud error instead.
	return nil, errors.New("This ColumnFilter does not currently support JSON-serialization. Pass the plain query string instead (or add JSON support).")
}
