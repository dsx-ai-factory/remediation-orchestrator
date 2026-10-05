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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func hashSessionID(id string) string {
	h := sha256.Sum256([]byte(id))
	return hex.EncodeToString(h[:])
}

// ErrSessionNotFound is returned when a session ID does not exist or has expired.
var ErrSessionNotFound = errors.New("session not found")

// PgStore implements Store backed by PostgreSQL.
type PgStore struct {
	pool *pgxpool.Pool
}

func NewPgStore(pool *pgxpool.Pool) *PgStore {
	return &PgStore{pool: pool}
}

func (s *PgStore) Create(ctx context.Context, sessionID, rawToken string, expiresAt time.Time) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO auth_sessions (session_id, raw_token, expires_at)
		 VALUES (@session_id, @raw_token, @expires_at)
		 ON CONFLICT (session_id) DO UPDATE SET raw_token = @raw_token, expires_at = @expires_at`,
		pgx.NamedArgs{
			"session_id": hashSessionID(sessionID),
			"raw_token":  rawToken,
			"expires_at": expiresAt,
		})
	if err != nil {
		return fmt.Errorf("creating session: %w", err)
	}
	return nil
}

func (s *PgStore) Lookup(ctx context.Context, sessionID string) (string, error) {
	var rawToken string
	err := s.pool.QueryRow(ctx,
		`SELECT raw_token FROM auth_sessions WHERE session_id = @session_id AND expires_at > now()`,
		pgx.NamedArgs{"session_id": hashSessionID(sessionID)}).Scan(&rawToken)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrSessionNotFound
	}
	if err != nil {
		return "", fmt.Errorf("looking up session: %w", err)
	}

	return rawToken, nil
}

func (s *PgStore) Delete(ctx context.Context, sessionID string) error {
	_, err := s.pool.Exec(ctx,
		`DELETE FROM auth_sessions WHERE session_id = @session_id`,
		pgx.NamedArgs{"session_id": hashSessionID(sessionID)})
	if err != nil {
		return fmt.Errorf("deleting session: %w", err)
	}
	return nil
}

func (s *PgStore) DeleteExpired(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM auth_sessions WHERE expires_at < now()`)
	if err != nil {
		return 0, fmt.Errorf("deleting expired sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}
