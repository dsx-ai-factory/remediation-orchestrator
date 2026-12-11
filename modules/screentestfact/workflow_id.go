// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"crypto/sha256"
	"fmt"
	"unicode/utf8"
)

// MaxWorkflowIDLength is the workflow ID limit for Temporal backed by PostgreSQL.
const MaxWorkflowIDLength = 255

// ClampWorkflowID shortens long workflow IDs and retains a SHA-256 suffix to
// distinguish IDs that differ beyond the retained prefix.
func ClampWorkflowID(workflowID string, maxLen int) string {
	if len(workflowID) <= maxLen {
		return workflowID
	}
	hashSuffix := fmt.Sprintf("-%x", sha256.Sum256([]byte(workflowID)))
	return runeBoundaryPrefix(workflowID, maxLen-len(hashSuffix)) + hashSuffix
}

// runeBoundaryPrefix cuts s to at most n bytes at a UTF-8 rune boundary.
func runeBoundaryPrefix(s string, n int) string {
	if n >= len(s) {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
