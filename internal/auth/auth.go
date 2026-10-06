// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package auth

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

// Claims is an alias for token.Claims so that existing callers (e.g.
// router/user.go) do not need to change their import.
type Claims = token.Claims
