// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jql

// Parse is the main entry point for JQL parsing
// Uses default context (current time, UTC timezone, no user set)
func Parse(jqlStr string) (Query[FieldSource], error) {
	return ParseWithContext(jqlStr, DefaultContext())
}

// ParseWithContext allows passing custom context for JQL functions
// Context provides runtime state like current user, current time, timezone
func ParseWithContext(jqlStr string, ctx *Context) (Query[FieldSource], error) {
	funcMap := BuildFunctionMap(ctx)
	return Compile[FieldSource](jqlStr, funcMap)
}
