// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package modules

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
)

type fakeSmokeTest struct {
	id, module, display, description string
}

func (f fakeSmokeTest) ID() string          { return f.id }
func (f fakeSmokeTest) ModuleName() string  { return f.module }
func (f fakeSmokeTest) DisplayName() string { return f.display }
func (f fakeSmokeTest) Description() string { return f.description }

type fakeInProcess struct {
	fakeSmokeTest
	run func(ctx context.Context, sc SmokeTestContext, inputs json.RawMessage) (SmokeTestResult, error)
}

func (f fakeInProcess) Run(ctx context.Context, sc SmokeTestContext, inputs json.RawMessage) (SmokeTestResult, error) {
	return f.run(ctx, sc, inputs)
}

func registerTestSmokeTest(t *testing.T, st SmokeTest) {
	t.Helper()
	RegisterSmokeTest(st)
	id := st.ID()
	t.Cleanup(func() {
		delete(smokeTestRegistry, id)
		if idx := slices.Index(smokeTestOrder, id); idx >= 0 {
			smokeTestOrder = slices.Delete(smokeTestOrder, idx, idx+1)
		}
	})
}

func TestRegisterSmokeTest_Dedupe(t *testing.T) {
	first := fakeSmokeTest{id: "mod.a", module: "mod", display: "A1"}
	second := fakeSmokeTest{id: "mod.a", module: "mod", display: "A2"}
	registerTestSmokeTest(t, first)
	registerTestSmokeTest(t, second)

	got, ok := GetSmokeTest("mod.a")
	if !ok {
		t.Fatalf("GetSmokeTest(mod.a) = !ok, want ok")
	}
	if got.DisplayName() != "A2" {
		t.Errorf("DisplayName = %q, want %q (second registration should win)", got.DisplayName(), "A2")
	}
	count := 0
	for _, id := range smokeTestOrder {
		if id == "mod.a" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("smokeTestOrder contains mod.a %d times, want 1 (re-registration must not duplicate order slot)", count)
	}
}

func TestGetSmokeTest_HitAndMiss(t *testing.T) {
	registerTestSmokeTest(t, fakeSmokeTest{id: "mod.hit", module: "mod"})

	tests := []struct {
		name   string
		id     string
		wantOK bool
	}{
		{name: "registered id", id: "mod.hit", wantOK: true},
		{name: "unregistered id", id: "mod.miss", wantOK: false},
		{name: "empty id", id: "", wantOK: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := GetSmokeTest(tc.id)
			if ok != tc.wantOK {
				t.Errorf("GetSmokeTest(%q) ok = %v, want %v", tc.id, ok, tc.wantOK)
			}
		})
	}
}

func TestListSmokeTests_PreservesRegistrationOrder(t *testing.T) {
	registerTestSmokeTest(t, fakeSmokeTest{id: "alpha.one", module: "alpha"})
	registerTestSmokeTest(t, fakeSmokeTest{id: "beta.one", module: "beta"})
	registerTestSmokeTest(t, fakeSmokeTest{id: "alpha.two", module: "alpha"})

	var got []string
	for _, st := range ListSmokeTests() {
		if strings.HasPrefix(st.ID(), "alpha.") || strings.HasPrefix(st.ID(), "beta.") {
			got = append(got, st.ID())
		}
	}
	want := []string{"alpha.one", "beta.one", "alpha.two"}
	if !slices.Equal(got, want) {
		t.Errorf("ListSmokeTests order = %v, want %v", got, want)
	}
}

func TestListSmokeTestsForModule(t *testing.T) {
	registerTestSmokeTest(t, fakeSmokeTest{id: "alpha.one", module: "alpha"})
	registerTestSmokeTest(t, fakeSmokeTest{id: "beta.one", module: "beta"})
	registerTestSmokeTest(t, fakeSmokeTest{id: "alpha.two", module: "alpha"})

	tests := []struct {
		name   string
		module string
		want   []string
	}{
		{name: "module with two tests", module: "alpha", want: []string{"alpha.one", "alpha.two"}},
		{name: "module with one test", module: "beta", want: []string{"beta.one"}},
		{name: "unregistered module", module: "gamma", want: nil},
		{name: "empty module name", module: "", want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, st := range ListSmokeTestsForModule(tc.module) {
				got = append(got, st.ID())
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("ListSmokeTestsForModule(%q) = %v, want %v", tc.module, got, tc.want)
			}
		})
	}
}

func TestInProcessSmokeTest_RunsThroughInterface(t *testing.T) {
	called := false
	wantID := identity.ForUser("actor-1", "session-1").WithTenant(identity.TenantIdentity{TenantUUID: "tenant-1"})
	st := fakeInProcess{
		fakeSmokeTest: fakeSmokeTest{id: "mod.run", module: "mod"},
		run: func(ctx context.Context, sc SmokeTestContext, inputs json.RawMessage) (SmokeTestResult, error) {
			called = true
			if sc.Identity != wantID {
				t.Errorf("sc.Identity = %+v, want %+v", sc.Identity, wantID)
			}
			return SmokeTestResult{Status: SmokeTestPassed, Message: "ok"}, nil
		},
	}
	registerTestSmokeTest(t, st)

	got, ok := GetSmokeTest("mod.run")
	if !ok {
		t.Fatal("expected to find registered test")
	}
	ip, ok := got.(InProcessSmokeTest)
	if !ok {
		t.Fatalf("registered test does not satisfy InProcessSmokeTest")
	}
	res, err := ip.Run(context.Background(), SmokeTestContext{Identity: wantID, ConfigID: 7}, json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if !called {
		t.Error("Run() was not invoked")
	}
	if res.Status != SmokeTestPassed {
		t.Errorf("Status = %q, want %q", res.Status, SmokeTestPassed)
	}
}
