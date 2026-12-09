// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

type heldConfigReader struct {
	current  atomic.Pointer[tenant.ConfigSnapshot]
	holdNext atomic.Bool
	started  chan struct{}
	release  chan struct{}
}

func (g *heldConfigReader) GetDynamicConfigSnapshot(ctx context.Context, _ string) (*tenant.ConfigSnapshot, error) {
	snapshot := g.current.Load()
	if g.holdNext.Swap(false) {
		close(g.started)
		select {
		case <-g.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return snapshot, nil
}

func (*heldConfigReader) GetDynamicConfigSnapshotByRef(context.Context, string, tenant.ConfigRef) (*tenant.ConfigSnapshot, error) {
	panic("HTTP routing reads the active config")
}

func TestConcurrentTenantMuxLookups(t *testing.T) {
	t.Parallel()
	first := &tenant.ConfigSnapshot{ConfigRef: tenant.ConfigRef{ConfigID: 1}, ConfigTOML: `datacenter = "first"`}
	second := &tenant.ConfigSnapshot{ConfigRef: tenant.ConfigRef{ConfigID: 2}, ConfigTOML: `datacenter = "second"`}
	getter := &heldConfigReader{started: make(chan struct{}), release: make(chan struct{})}
	getter.current.Store(first)
	build, _ := NewCachedDynamicHTTPMuxBuilder(slogt.New(t), getter, NoopModuleInfra())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	original, err := build(ctx, "same-tenant")
	if err != nil {
		t.Fatal(err)
	}

	type result struct {
		mux *http.ServeMux
		err error
	}
	start := func() <-chan result {
		ch := make(chan result, 1)
		go func() {
			mux, err := build(ctx, "same-tenant")
			ch <- result{mux, err}
		}()
		return ch
	}
	await := func(ch <-chan result) *http.ServeMux {
		t.Helper()
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatal(r.err)
			}
			return r.mux
		case <-ctx.Done():
			t.Fatal("timed out waiting for tenant mux")
			return nil
		}
	}

	getter.holdNext.Store(true)
	stale := start()
	select {
	case <-getter.started:
	case <-ctx.Done():
		t.Fatal("first request never reached the config read")
	}

	// The second request must finish before we release the first read.
	getter.current.Store(second)
	current := await(start())
	if current == original {
		t.Fatal("new config reused the old mux")
	}
	close(getter.release)
	if got := await(stale); got != current {
		t.Fatal("delayed read returned a retired mux")
	}
}
