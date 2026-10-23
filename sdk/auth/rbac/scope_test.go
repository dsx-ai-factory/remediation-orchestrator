// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package rbac

import (
	"context"
	"testing"
)

func TestAllowed(t *testing.T) {
	t.Run("no checker in context is fail closed", func(t *testing.T) {
		if Allowed(context.Background(), ScopeWorkflowList) {
			t.Fatal("Allowed() = true, want false")
		}
	})

	t.Run("checker grants scope", func(t *testing.T) {
		ctx := ContextWithScopeChecker(context.Background(), func(_ context.Context, scope string) bool {
			return scope == ScopeWorkflowList
		})
		if !Allowed(ctx, ScopeWorkflowList) {
			t.Fatal("Allowed() = false, want true")
		}
		if Allowed(ctx, ScopeWorkflowAdmin) {
			t.Fatal("Allowed() = true, want false")
		}
	})
}
