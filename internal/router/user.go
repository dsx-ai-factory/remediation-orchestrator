// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package router

import (
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

// UserFromRequest extracts the user email from the request context.
// The auth middleware populates claims via the provider chain (Dex, NVProxy).
// Returns store.DefaultUser if no provider could authenticate the request.
func UserFromRequest(r *http.Request) string {
	if user := auth.UserIDFromContext(r.Context()); user != "" {
		return user
	}
	return store.DefaultUser
}
