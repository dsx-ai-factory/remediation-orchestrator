// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBoundedDCGMStderrSummary(t *testing.T) {
	t.Parallel()

	if got := boundedDCGMStderrSummary("  synthetic warning\n"); got != "synthetic warning" {
		t.Fatalf("boundedDCGMStderrSummary() = %q, want trimmed warning", got)
	}

	got := boundedDCGMStderrSummary(strings.Repeat("é", dcgmStderrSummaryMaxBytes))
	if len(got) > dcgmStderrSummaryMaxBytes {
		t.Fatalf("boundedDCGMStderrSummary() bytes = %d, want at most %d", len(got), dcgmStderrSummaryMaxBytes)
	}
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "... [truncated]") {
		t.Fatalf("boundedDCGMStderrSummary() = %q, want valid UTF-8 truncation marker", got)
	}
}
