// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

// cdc_memstore_test.go — in-memory cdcStore + changeLog, the hermetic unit-
// test fixture for everything that used to run against the disk backend.
// TEST-ONLY (this file is *_test.go, so it never links into production or the
// local rig — both of those use the s3 backend). It mirrors the store
// contract closely enough for the store/manifest/change-log tests: root
// blobs and run namespaces are disjoint, listRuns returns runs only, delete
// is idempotent, List is a STRING-prefix match, and path-escaping runIDs are
// rejected.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// --- memStore: in-memory cdcStore -----------------------------------------

type memStore struct {
	mu    sync.Mutex
	state map[string][]byte  // root blobs: name -> data
	runs  map[string]*memLog // runID -> change-log
}

func (m *memStore) close() error { return nil }

func newMemStore() *memStore {
	return &memStore{state: map[string][]byte{}, runs: map[string]*memLog{}}
}

func (m *memStore) where() string { return "mem://" }

func (m *memStore) readState(_ context.Context, name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.state[name]
	if !ok {
		return nil, nil // absent = (nil, nil), same as the s3 store
	}
	return append([]byte(nil), b...), nil
}

func (m *memStore) writeState(_ context.Context, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state[name] = append([]byte(nil), data...)
	return nil
}

func (m *memStore) deleteState(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.state, name)
	return nil
}

func (m *memStore) listRuns(_ context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.runs))
	for k := range m.runs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

func (m *memStore) deleteRun(_ context.Context, runID string) error {
	if runID == "" || strings.ContainsAny(runID, `/\`) || runID == "." || runID == ".." {
		return fmt.Errorf("invalid runID %q", runID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.runs, runID)
	return nil
}

func (m *memStore) changeLogFor(runID string) (changeLog, error) {
	if runID == "" || strings.ContainsAny(runID, `/\`) {
		return nil, fmt.Errorf("invalid runID %q", runID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.runs[runID]
	if !ok {
		l = newMemLog()
		m.runs[runID] = l
	}
	return l, nil
}

var _ cdcStore = (*memStore)(nil)

// --- memLog: in-memory changeLog ------------------------------------------

type memLog struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func newMemLog() *memLog { return &memLog{objs: map[string][]byte{}} }

func (l *memLog) Put(_ context.Context, key string, data []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.objs[key] = append([]byte(nil), data...)
	return nil
}

func (l *memLog) List(ctx context.Context, prefix string) ([]string, error) {
	return l.ListFrom(ctx, prefix, "")
}

func (l *memLog) ListFrom(_ context.Context, prefix, startAfter string) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for k := range l.objs {
		if strings.HasPrefix(k, prefix) && k > startAfter {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (l *memLog) Read(_ context.Context, key string) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.objs[key]
	if !ok {
		// Same contract as the s3/gcs stores: absent keys wrap the sentinel so
		// errors.Is(err, errChangeLogKeyNotFound) works against the memstore.
		return nil, fmt.Errorf("read change-log key %q: %w", key, errChangeLogKeyNotFound)
	}
	return append([]byte(nil), b...), nil
}

func (l *memLog) Delete(_ context.Context, key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.objs, key) // idempotent
	return nil
}

func (l *memLog) SizeBytes(_ context.Context) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var n int64
	for _, b := range l.objs {
		n += int64(len(b))
	}
	return n, nil
}

var _ changeLog = (*memLog)(nil)
