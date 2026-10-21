// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

type dispatchPause struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newDispatchPause() *dispatchPause {
	return &dispatchPause{entered: make(chan struct{}), release: make(chan struct{})}
}

func (p *dispatchPause) wait(ctx context.Context) error {
	p.once.Do(func() { close(p.entered) })
	select {
	case <-p.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type pausedFixtureCore struct {
	nicopb.ForgeClient
	preflight, forward *dispatchPause
}

func (c *pausedFixtureCore) FindMachinesByIds(ctx context.Context, r *nicopb.MachinesByIdsRequest, opts ...grpc.CallOption) (*nicopb.MachineList, error) {
	if err := c.preflight.wait(ctx); err != nil {
		return nil, err
	}
	return c.ForgeClient.FindMachinesByIds(ctx, r, opts...)
}

func (c *pausedFixtureCore) AdminPowerControl(ctx context.Context, r *nicopb.AdminPowerControlRequest, opts ...grpc.CallOption) (*nicopb.AdminPowerControlResponse, error) {
	if err := c.forward.wait(ctx); err != nil {
		return nil, err
	}
	return c.ForgeClient.AdminPowerControl(ctx, r, opts...)
}

type pausedFixtureTransport struct {
	base    http.RoundTripper
	forward *dispatchPause
}

func (p *pausedFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPatch {
		if err := p.forward.wait(r.Context()); err != nil {
			return nil, err
		}
	}
	return p.base.RoundTrip(r)
}

func TestDispatchExcludesCleanupThroughAcknowledgement(t *testing.T) {
	for _, action := range []string{"restart", "firmware"} {
		t.Run(action, func(t *testing.T) {
			f, u, _, tc := newAdapterFixture(t, action, "recovery")
			if _, err := f.operation(t.Context(), AdapterRequest{Operation: "prepare", Case: tc}); err != nil {
				t.Fatal(err)
			}
			// Cleanup need not open a broker connection for this concurrency regression.
			f.relay.baseline = nil
			preflight, forward := newDispatchPause(), newDispatchPause()
			var releaseForward sync.Once
			continueForward := func() { releaseForward.Do(func() { close(forward.release) }) }
			defer continueForward()
			f.core = &pausedFixtureCore{ForgeClient: u, preflight: preflight, forward: forward}
			f.http.Transport = &pausedFixtureTransport{base: f.http.Transport, forward: forward}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			dispatchDone := make(chan error, 1)
			go func() {
				if action == "restart" {
					_, err := (&fixtureCore{f: f}).AdminPowerControl(ctx, &nicopb.AdminPowerControlRequest{MachineId: proto.String(tc.DpuIDs[0]), Action: nicopb.AdminPowerControlRequest_GracefulRestart})
					dispatchDone <- err
				} else {
					r := httptest.NewRequest(http.MethodPatch, "/v2/org/test/nico/machine/host-1/dpu/reprovision", strings.NewReader(`{"mode":"Set","acknowledgeAttachedInstance":false}`)).WithContext(ctx)
					r.Header.Set("Authorization", "Bearer fixture-only")
					w := httptest.NewRecorder()
					f.serveREST(w, r)
					var err error
					if w.Code != http.StatusAccepted {
						err = fmt.Errorf("dispatch status %d", w.Code)
					}
					dispatchDone <- err
				}
			}()
			waitEntered := func(p *dispatchPause) {
				t.Helper()
				select {
				case <-p.entered:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			waitResult := func(done <-chan error) {
				t.Helper()
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			requireExclusion := func() {
				t.Helper()
				if f.opMu.TryLock() {
					f.opMu.Unlock()
					t.Fatal("cleanup is not excluded during dispatch")
				}
			}
			waitEntered(preflight)
			requireExclusion()
			close(preflight.release)
			waitEntered(forward)
			requireExclusion()
			cleanupDone := make(chan error, 1)
			go func() { _, err := f.operation(ctx, AdapterRequest{Operation: "cleanup", Case: tc}); cleanupDone <- err }()
			// A crash before acknowledgement must still reload the exact held case.
			recovered := newFixture(f.cfg, u)
			if err := recovered.loadJournal(); err != nil {
				t.Fatal(err)
			}
			active, ok := recovered.target()
			if !ok || active.ID() != tc.ID() || !recovered.quarantined || recovered.attempts != 1 || recovered.powers+recovered.sets != 1 {
				t.Fatal("in-flight dispatch journal lost case ownership")
			}
			continueForward()
			waitResult(dispatchDone)
			waitResult(cleanupDone)
			if _, active := f.target(); active || u.powers+u.sets != 1 {
				t.Fatal("dispatch and cleanup did not complete in order")
			}
			recovered = newFixture(f.cfg, u)
			if err := recovered.loadJournal(); err != nil {
				t.Fatal(err)
			}
			if _, active := recovered.target(); active {
				t.Fatal("completed cleanup left an active journal")
			}
		})
	}
}

func TestDispatchRechecksCaseBeforeJournaling(t *testing.T) {
	for _, action := range []string{"restart", "firmware"} {
		t.Run(action, func(t *testing.T) {
			f, u, _, tc := newAdapterFixture(t, action, "recovery")
			if _, err := f.operation(t.Context(), AdapterRequest{Operation: "prepare", Case: tc}); err != nil {
				t.Fatal(err)
			}
			f.relay.baseline = nil
			if _, err := f.operation(t.Context(), AdapterRequest{Operation: "cleanup", Case: tc}); err != nil {
				t.Fatal(err)
			}
			if err := f.dispatchGate(t.Context(), tc, action); err == nil {
				t.Fatal("cleaned-up case allowed dispatch")
			}
			if f.attempts != 0 || f.powers+f.sets != 0 || u.powers+u.sets != 0 {
				t.Fatal("inactive dispatch changed the action ledger")
			}
		})
	}
}
