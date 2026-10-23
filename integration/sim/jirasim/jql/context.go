// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jql

import "time"

// Context provides runtime state for JQL functions
type Context struct {
	CurrentUser  string
	CurrentTime  time.Time
	TimeLocation *time.Location
}

// DefaultContext creates a context with current time and UTC location
func DefaultContext() *Context {
	return &Context{
		CurrentTime:  time.Now(),
		TimeLocation: time.UTC,
	}
}
