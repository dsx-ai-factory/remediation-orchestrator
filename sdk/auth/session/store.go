// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
