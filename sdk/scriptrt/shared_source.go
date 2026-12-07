// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"container/list"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// sharedSources holds one copy of each script text per tenant, so the cached
// workflow runs of a script share its text instead of each keeping its own
// decoded copy. It is bounded, so it stays small after the runs end. It holds
// only immutable strings, never a Script.
var sharedSources = newSourcePool(16<<20, 4096)

type sourceKey struct {
	contents string
	tenant   uuid.UUID
}

// sourcePool is a least recently used set of strings, bounded by total bytes
// and by entry count.
type sourcePool struct {
	values     map[sourceKey]*list.Element
	recent     list.List
	bytes      int
	maxBytes   int
	maxEntries int
	mu         sync.Mutex
}

func newSourcePool(maxBytes, maxEntries int) *sourcePool {
	return &sourcePool{values: make(map[sourceKey]*list.Element), maxBytes: maxBytes, maxEntries: maxEntries}
}

// intern returns the pooled string equal to contents for the tenant, adding
// contents when there is none. Dropping an entry never changes a string a
// caller already holds; the next decode of that text just adds a new copy.
func (p *sourcePool) intern(tenant uuid.UUID, contents string) string {
	if contents == "" || len(contents) > p.maxBytes || p.maxEntries <= 0 {
		return contents
	}
	key := sourceKey{contents: contents, tenant: tenant}
	p.mu.Lock()
	defer p.mu.Unlock()
	if entry := p.values[key]; entry != nil {
		p.recent.MoveToFront(entry)
		return entry.Value.(sourceKey).contents
	}
	for p.bytes+len(contents) > p.maxBytes || len(p.values) >= p.maxEntries {
		entry := p.recent.Back()
		old := entry.Value.(sourceKey)
		delete(p.values, old)
		p.bytes -= len(old.contents)
		p.recent.Remove(entry)
	}
	// Clone so the pool never keeps alive a larger buffer the text was cut from.
	key.contents = strings.Clone(contents)
	p.values[key] = p.recent.PushFront(key)
	p.bytes += len(contents)
	return key.contents
}
