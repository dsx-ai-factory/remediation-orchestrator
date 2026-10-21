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
