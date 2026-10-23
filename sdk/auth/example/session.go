// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"sync"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/session"
)

// memStore is an in-memory session.Store for auth/example
type memStore struct {
	mu       sync.Mutex
	sessions map[string]memSession
}

type memSession struct {
	rawToken  string
	expiresAt time.Time
}

func newMemStore() *memStore {
	return &memStore{sessions: make(map[string]memSession)}
}

func (m *memStore) Create(_ context.Context, sessionID, rawToken string, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[sessionID] = memSession{rawToken: rawToken, expiresAt: expiresAt}
	return nil
}

func (m *memStore) Lookup(_ context.Context, sessionID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok || time.Now().After(s.expiresAt) {
		return "", session.ErrSessionNotFound
	}
	return s.rawToken, nil
}

func (m *memStore) Delete(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, sessionID)
	return nil
}

func (m *memStore) DeleteExpired(_ context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for k, s := range m.sessions {
		if time.Now().After(s.expiresAt) {
			delete(m.sessions, k)
			n++
		}
	}
	return n, nil
}
