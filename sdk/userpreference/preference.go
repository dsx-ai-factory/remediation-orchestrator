// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package userpreference

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

// Each kind owns its payload validation; storage and HTTP routing stay shared.
var kinds = map[string]func(string, json.RawMessage) error{
	"table":      validateTable,
	"navigation": validateNavigation,
}

// MaxRevision keeps revisions exactly representable by browser JavaScript.
const MaxRevision int64 = 1<<53 - 1

// ErrStaleRevision prevents late requests from overwriting newer snapshots.
var ErrStaleRevision = errors.New("preference revision is no longer current")

// Document carries ordering metadata separately from the kind-specific payload.
// Clients advance Revision before each write and retry conflicts from a fresh read.
type Document struct {
	Value    json.RawMessage
	Revision int64
}

// ValidateKind prevents new routes from bypassing the registered payload contracts.
func ValidateKind(kind string) error {
	if _, ok := kinds[kind]; !ok {
		return fmt.Errorf("unsupported preference kind %q", kind)
	}
	return nil
}

// Validate keeps API writes and stored reads under the same payload contract.
// Keys can select distinct documents within a kind, such as navigation layout
// and pinned pages, so one setting cannot overwrite another payload type.
func Validate(kind, key string, data json.RawMessage) error {
	if err := ValidateKind(kind); err != nil {
		return err
	}
	return kinds[kind](key, data)
}

// ValidateKey keeps stored keys addressable through the HTTP API without
// ambiguous path separators.
func ValidateKey(key string) error {
	const maxKeyBytes = 128
	if key == "" || len(key) > maxKeyBytes || !utf8.ValidString(key) {
		return fmt.Errorf("must be nonempty valid UTF-8 and at most %d bytes", maxKeyBytes)
	}
	for _, r := range key {
		if unicode.IsControl(r) || unicode.IsSpace(r) || r == '/' || r == '\\' {
			return errors.New("must not contain whitespace, control characters, or path separators")
		}
	}
	return nil
}

// Store scopes preferences by user, kind, and key so new preference kinds do not
// require separate tables or persistence implementations.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore rejects missing persistence at setup, before handlers accept writes.
func NewStore(pool *pgxpool.Pool) (*Store, error) {
	if pool == nil {
		return nil, errors.New("userpreference: nil database pool")
	}
	return &Store{pool: pool}, nil
}

// Load distinguishes an absent record from a saved empty payload so clients can
// migrate legacy preferences only when no backend record exists.
func (s *Store) Load(ctx context.Context, userID, kind, key string) (Document, bool, error) {
	if err := ValidateKind(kind); err != nil {
		return Document{}, false, err
	}
	if err := ValidateKey(key); err != nil {
		return Document{}, false, fmt.Errorf("invalid preference key: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT preferences AS value, revision
		FROM user_preferences
		WHERE user_id = @user_id AND kind = @kind AND key = @key
	`, pgx.NamedArgs{"user_id": userID, "kind": kind, "key": key})
	if err != nil {
		return Document{}, false, fmt.Errorf("load user preferences: %w", err)
	}
	document, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[Document])
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, false, nil
	}
	if err != nil {
		return Document{}, false, fmt.Errorf("load user preferences: %w", err)
	}
	if err := Validate(kind, key, document.Value); err != nil {
		return Document{}, false, fmt.Errorf("invalid stored user preferences: %w", err)
	}
	return document, true, nil
}

// Save replaces all overrides, including removals, and rejects older revisions.
// This allows a page-exit write to overtake a request still in flight safely.
func (s *Store) Save(ctx context.Context, userID, kind, key string, document Document) error {
	if err := ValidateKey(key); err != nil {
		return fmt.Errorf("invalid preference key: %w", err)
	}
	if err := Validate(kind, key, document.Value); err != nil {
		return err
	}
	if document.Revision <= 0 || document.Revision > MaxRevision {
		return errors.New("invalid preference revision")
	}
	result, err := s.pool.Exec(ctx, `
		INSERT INTO user_preferences (user_id, kind, key, preferences, revision)
		VALUES (@user_id, @kind, @key, @preferences::jsonb, @revision)
		ON CONFLICT (user_id, kind, key) DO UPDATE
		SET preferences = EXCLUDED.preferences, revision = EXCLUDED.revision, updated_at = now()
		WHERE user_preferences.revision < EXCLUDED.revision
	`, pgx.NamedArgs{"user_id": userID, "kind": kind, "key": key, "preferences": string(document.Value), "revision": document.Revision})
	if err != nil {
		return fmt.Errorf("save user preferences: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrStaleRevision
	}
	return nil
}

// Navigation resets must retain revisions so stale tabs cannot overwrite newer
// choices. Table documents retain their existing absence-based reset contract.
func (s *Store) Delete(ctx context.Context, userID, kind, key string) error {
	if err := ValidateKind(kind); err != nil {
		return err
	}
	if err := ValidateKey(key); err != nil {
		return fmt.Errorf("invalid preference key: %w", err)
	}
	if kind == "navigation" {
		return s.resetNavigation(ctx, userID, key)
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM user_preferences WHERE user_id = @user_id AND kind = @kind AND key = @key`, pgx.NamedArgs{"user_id": userID, "kind": kind, "key": key})
	if err != nil {
		return fmt.Errorf("delete user preferences: %w", err)
	}
	return nil
}

type storeContextKey struct{}

// WithStore makes preferences available during rendering without threading a
// storage dependency through every page handler.
func WithStore(next http.Handler, preferenceStore *Store) (http.Handler, error) {
	if preferenceStore == nil {
		return nil, errors.New("userpreference: nil store")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), storeContextKey{}, preferenceStore)
		next.ServeHTTP(w, r.WithContext(ctx))
	}), nil
}

// EnabledForRequest preserves browser-managed preferences in handlers that do
// not install backend preference storage.
func EnabledForRequest(r *http.Request) bool {
	preferenceStore, ok := r.Context().Value(storeContextKey{}).(*Store)
	return ok && preferenceStore != nil
}

// UserIDFromRequest keeps API writes and rendered reads under the same identity;
// anonymous local requests share the development user.
func UserIDFromRequest(r *http.Request) string {
	return userIDFromContext(r.Context())
}

func userIDFromContext(ctx context.Context) string {
	if userID := token.UserIDFromContext(ctx); userID != "" {
		return userID
	}
	return store.DefaultUser
}
