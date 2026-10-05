// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"
)

func TestWrapAsNonRetryable_PreservesNonRetryableApplicationError(t *testing.T) {
	innerType := "KubernetesPodNotRunningError"
	inner := temporal.NewNonRetryableApplicationError("pod was deleted", innerType, nil)

	wrapped := WrapAsNonRetryable(inner, "existing pod failed to reach Running state")

	// Must be *temporal.ApplicationError as a *direct* type, since Temporal's
	// activity-error-to-failure-proto conversion uses a type switch (not errors.As).
	appErr, ok := wrapped.(*temporal.ApplicationError)
	if !ok {
		t.Fatalf("expected *temporal.ApplicationError directly, got %T", wrapped)
	}
	if !appErr.NonRetryable() {
		t.Error("expected wrapped error to remain non-retryable")
	}
	if appErr.Type() != innerType {
		t.Errorf("expected type %q, got %q", innerType, appErr.Type())
	}
	if got := wrapped.Error(); !strings.Contains(got, "existing pod failed to reach Running state") ||
		!strings.Contains(got, "pod was deleted") {
		t.Errorf("expected wrapped message to contain outer and inner context, got %q", got)
	}
}

func TestWrapAsNonRetryable_WrapsPlainError(t *testing.T) {
	inner := errors.New("boom")
	wrapped := WrapAsNonRetryable(inner, "outer %s", "context")

	if _, ok := wrapped.(*temporal.ApplicationError); ok {
		t.Fatalf("did not expect *temporal.ApplicationError for plain error, got %T", wrapped)
	}
	if !errors.Is(wrapped, inner) {
		t.Errorf("expected wrapped chain to include inner error via %%w, got %v", wrapped)
	}
	if got := wrapped.Error(); got != "outer context: boom" {
		t.Errorf("expected %q, got %q", "outer context: boom", got)
	}
}

func TestWrapAsNonRetryable_PreservesThroughFmtErrorfChain(t *testing.T) {
	innerType := "PodDeleted"
	inner := temporal.NewNonRetryableApplicationError("pod was deleted", innerType, nil)
	// Worst case: the non-retryable error is already buried under a fmt.Errorf
	// wrapper before reaching the helper. errors.As must still unearth it.
	buried := fmt.Errorf("upstream: %w", inner)

	wrapped := WrapAsNonRetryable(buried, "existing pod failed to reach Running state")

	appErr, ok := wrapped.(*temporal.ApplicationError)
	if !ok {
		t.Fatalf("expected *temporal.ApplicationError directly, got %T", wrapped)
	}
	if !appErr.NonRetryable() {
		t.Error("expected non-retryable to survive through an intermediate fmt.Errorf wrapper")
	}
	if appErr.Type() != innerType {
		t.Errorf("expected type %q, got %q", innerType, appErr.Type())
	}
}
