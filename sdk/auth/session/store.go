// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package session

import (
	"context"
	"time"
)

// CookieName is the HTTP cookie that carries the session ID.
const CookieName = "maestro_session"

// Store manages server-side auth sessions that map session IDs to raw OIDC
// tokens. Tokens with many groups can exceed the 4 KB cookie limit, so we
// store them server-side and put only a random session ID in the cookie.
type Store interface {
	Create(ctx context.Context, sessionID, rawToken string, expiresAt time.Time) error
	Lookup(ctx context.Context, sessionID string) (rawToken string, err error)
	Delete(ctx context.Context, sessionID string) error
	DeleteExpired(ctx context.Context) (int64, error)
}
