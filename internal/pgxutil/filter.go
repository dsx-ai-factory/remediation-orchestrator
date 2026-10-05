// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package pgxutil provides utilities for working with pgx.
package pgxutil

import (
	"fmt"
	"maps"
	"strings"

	"github.com/jackc/pgx/v5"
)

// FilterBuilder helps construct dynamic WHERE clauses for SQL queries.
type FilterBuilder struct {
	conditions []string
	args       pgx.NamedArgs
}

// NewFilterBuilder creates a new FilterBuilder.
func NewFilterBuilder() *FilterBuilder {
	return &FilterBuilder{args: pgx.NamedArgs{}}
}

// Eq adds an equality condition: field = @field.
func (f *FilterBuilder) Eq(field string, value any) *FilterBuilder {
	f.conditions = append(f.conditions, fmt.Sprintf("%s = @%s", field, field))
	f.args[field] = value
	return f
}

// Apply adds a condition from a ColumnFilter.
func (f *FilterBuilder) Apply(column, paramName string, cf ColumnFilter) *FilterBuilder {
	cond, args := cf.SQLCondition(column, paramName)
	f.conditions = append(f.conditions, cond)
	maps.Copy(f.args, args)
	return f
}

// Build returns the WHERE clause fragment and named arguments.
// Returns empty string if no conditions were added.
// The clause includes a leading " AND " for easy appending to existing WHERE.
func (f *FilterBuilder) Build() (string, pgx.NamedArgs) {
	if len(f.conditions) == 0 {
		return "", f.args
	}
	return " AND " + strings.Join(f.conditions, " AND "), f.args
}
