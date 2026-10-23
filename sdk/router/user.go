// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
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
