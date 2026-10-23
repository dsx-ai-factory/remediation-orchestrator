// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// Claims is an alias for token.Claims so that existing callers (e.g.
// router/user.go) do not need to change their import.
type Claims = token.Claims
