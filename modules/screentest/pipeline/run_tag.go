// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"fmt"
	"regexp"
	"strings"
)

// RunTagMaxLength is the longest tag a screentest run may carry
const RunTagMaxLength = 128

// ErrInvalidRunTag refuses a tag outside the run-tag rules
var ErrInvalidRunTag = fmt.Errorf(
	"a run tag is a word or key:value using only letters, numbers, '_' '.' '-' (max %d chars)", RunTagMaxLength)

var (
	runTagFormat = regexp.MustCompile(`^[A-Za-z0-9_.\-]+(:[A-Za-z0-9._\-]+)?$`)
	dotsOnly     = regexp.MustCompile(`^\.+$`)
)

// IsValidRunTag is the one answer to whether a screentest run may carry tag:
// launches, the tag APIs, and pipeline names, which are their runs' tag, all
// ask it. Surrounding whitespace is ignored
func IsValidRunTag(tag string) bool {
	t := strings.TrimSpace(tag)
	if len(t) == 0 || len(t) > RunTagMaxLength {
		return false
	}
	if !runTagFormat.MatchString(t) {
		return false
	}
	for _, part := range strings.SplitN(t, ":", 2) {
		if len(part) == 0 || dotsOnly.MatchString(part) {
			return false
		}
	}
	return true
}
