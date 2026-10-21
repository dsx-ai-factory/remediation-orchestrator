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

import (
	"time"
)

// makeCurrentUserFunc creates a function that returns the current user from context
// No-arg version - returns current user
func makeCurrentUserFunc(ctx *Context) func() string {
	return func() string {
		return ctx.CurrentUser
	}
}

// makeNowFunc creates a function that returns the current time from context
// No-arg version - returns current time
func makeNowFunc(ctx *Context) func() time.Time {
	return func() time.Time {
		return ctx.CurrentTime
	}
}

// makeStartOfDayFunc creates a function that returns start of day (00:00:00)
// No-arg version - uses current time from context
func makeStartOfDayFunc(ctx *Context) func() time.Time {
	return func() time.Time {
		t := ctx.CurrentTime
		y, m, d := t.In(ctx.TimeLocation).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, ctx.TimeLocation)
	}
}

// makeStartOfDayWithArgFunc creates a function that returns start of day for a given date
// One-arg version - takes a date/time argument
func makeStartOfDayWithArgFunc(ctx *Context) func(time.Time) time.Time {
	return func(t time.Time) time.Time {
		y, m, d := t.In(ctx.TimeLocation).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, ctx.TimeLocation)
	}
}

// makeEndOfDayFunc creates a function that returns end of day (23:59:59.999999999)
// No-arg version - uses current time from context
func makeEndOfDayFunc(ctx *Context) func() time.Time {
	return func() time.Time {
		t := ctx.CurrentTime
		y, m, d := t.In(ctx.TimeLocation).Date()
		return time.Date(y, m, d, 23, 59, 59, 999999999, ctx.TimeLocation)
	}
}

// makeEndOfDayWithArgFunc creates a function that returns end of day for a given date
// One-arg version - takes a date/time argument
func makeEndOfDayWithArgFunc(ctx *Context) func(time.Time) time.Time {
	return func(t time.Time) time.Time {
		y, m, d := t.In(ctx.TimeLocation).Date()
		return time.Date(y, m, d, 23, 59, 59, 999999999, ctx.TimeLocation)
	}
}

// BuildFunctionMap creates a function map with built-in JQL functions
func BuildFunctionMap(ctx *Context) map[string]any {
	return map[string]any{
		"currentUser": makeCurrentUserFunc(ctx),
		"now":         makeNowFunc(ctx),
		"startOfDay":  makeStartOfDayFunc(ctx),
		"endOfDay":    makeEndOfDayFunc(ctx),
	}
}
