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
