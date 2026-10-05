// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
