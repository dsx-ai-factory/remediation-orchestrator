// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
)

// resolverModule builds a module with just the pieces
// ResolveScreeningOperatingSystem touches: the screening image config, one
// routable hall, and the three activity stubs the resolver dispatches.
func resolverModule(t *testing.T) *Module {
	t.Helper()
	cfg := &ModuleConfig{
		Org:          "test",
		SSATokenURL:  "https://token.example.com/token",
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		ScreeningImage: ScreeningImageConfig{
			ManifestURL: testScreeningManifestURL,
		},
		DataHalls: []DataHallConfig{{
			Cluster:     "dh1",
			RESTBaseURL: "https://nico.example.com",
		}},
	}
	acts, err := newActivities(cfg)
	if err != nil {
		t.Fatalf("newActivities returned error: %v", err)
	}
	m := reconcilerModule()
	m.config = cfg
	m.activities = acts
	return m
}

func runResolver(t *testing.T, fake *fakeScreeningNICo, dataHall string) (*OperatingSystem, error) {
	t.Helper()
	env := newReconcilerEnv(fake)
	env.ExecuteWorkflow(resolverModule(t).ResolveScreeningOperatingSystem, dataHall)
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		return nil, err
	}
	var definition OperatingSystem
	if err := env.GetWorkflowResult(&definition); err != nil {
		t.Fatalf("decode workflow result: %v", err)
	}
	return &definition, nil
}

func TestResolveScreeningOperatingSystemReturnsTheCurrentDefinition(t *testing.T) {
	fake := newFakeScreeningNICo()
	fake.lookups["dh1"] = []lookupAnswer{osReady()}
	definition, err := runResolver(t, fake, "dh1")
	if err != nil {
		t.Fatalf("resolver returned error: %v", err)
	}
	if definition.ID != "os-1" || definition.Name != testScreeningOSName {
		t.Fatalf("resolver returned %q (%s), want os-1 named %q", definition.ID, definition.Name, testScreeningOSName)
	}
}

// An older image generation stays active under its own name; only the name
// the current manifest and CA key derive is the current definition.
func TestResolveScreeningOperatingSystemIgnoresOtherGenerations(t *testing.T) {
	stale := &OperatingSystem{
		ID:       "os-stale",
		Name:     "maestro-screening-deadbeef-deadbeef",
		Type:     OperatingSystemTypeIPXE,
		IsActive: true,
		Status:   OperatingSystemStatusReady,
	}
	fake := newFakeScreeningNICo()
	fake.lookups["dh1"] = []lookupAnswer{{stale, osRow(OperatingSystemStatusReady)}}
	definition, err := runResolver(t, fake, "dh1")
	if err != nil {
		t.Fatalf("resolver returned error: %v", err)
	}
	if definition.ID != "os-1" {
		t.Fatalf("resolver returned %q, want the current generation os-1", definition.ID)
	}
}

func TestResolveScreeningOperatingSystemErrors(t *testing.T) {
	tests := []struct {
		name    string
		answers []lookupAnswer
		want    string
	}{
		{name: "not registered", answers: []lookupAnswer{osMissing()}, want: "has no screening operating system"},
		{name: "not ready", answers: []lookupAnswer{osPending()}, want: "nothing safe to recreate"},
		{name: "errored", answers: []lookupAnswer{osErrored()}, want: "nothing safe to recreate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeScreeningNICo()
			fake.lookups["dh1"] = tt.answers
			if _, err := runResolver(t, fake, "dh1"); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("resolver error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestResolveScreeningOperatingSystemRejectsUnknownHall(t *testing.T) {
	fake := newFakeScreeningNICo()
	if _, err := runResolver(t, fake, "no-such-hall"); err == nil {
		t.Fatal("resolver accepted an unconfigured data hall")
	}
}

func TestResolveScreeningOperatingSystemRequiresAConfiguredImage(t *testing.T) {
	m := resolverModule(t)
	m.config.ScreeningImage = ScreeningImageConfig{}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(m.ResolveScreeningOperatingSystem, "dh1")
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "no screening image is configured") {
		t.Fatalf("resolver error = %v, want the unconfigured-image refusal", err)
	}
}

func TestRepairInstanceNameDefaultsAndOverrides(t *testing.T) {
	if name := repairInstanceName(CreateRepairInstanceArgs{MachineID: "fm1"}); name != "maestro-repair-fm1" {
		t.Fatalf("default name = %q, want maestro-repair-fm1", name)
	}
	if name := repairInstanceName(CreateRepairInstanceArgs{MachineID: "fm1", Name: "maestro-screening-fm1"}); name != "maestro-screening-fm1" {
		t.Fatalf("override name = %q, want maestro-screening-fm1", name)
	}
}

func TestFindMachineReturnsTheHallThatHasTheMachine(t *testing.T) {
	a := &activities{halls: []dataHallEntry{
		{cluster: "dh1", client: fakeClient(t, "fm-a")},
		{cluster: "grpc-only"},
		{cluster: "dh2", client: fakeClient(t, "fm-b")},
	}}
	result, err := a.FindMachineActivity(t.Context(), FindMachineArgs{MachineID: "fm-b"})
	if err != nil {
		t.Fatalf("FindMachineActivity returned error: %v", err)
	}
	if !result.Success || result.Cluster != "dh2" || result.Machine == nil || result.Machine.ID != "fm-b" || result.Machine.DataHall != "dh2" {
		t.Fatalf("result = %+v, want fm-b found in dh2", result)
	}
}

func TestFindInstanceReturnsTheHallThatHasTheInstance(t *testing.T) {
	a := &activities{halls: []dataHallEntry{
		{cluster: "dh1", client: fakeClient(t, "inst-a")},
		{cluster: "dh2", client: fakeClient(t, "inst-b")},
	}}
	result, err := a.FindInstanceActivity(t.Context(), FindInstanceArgs{InstanceID: "inst-b"})
	if err != nil {
		t.Fatalf("FindInstanceActivity returned error: %v", err)
	}
	if !result.Success || result.Cluster != "dh2" || result.Instance == nil || result.Instance.ID != "inst-b" {
		t.Fatalf("result = %+v, want inst-b found in dh2", result)
	}
	result, err = a.FindInstanceActivity(t.Context(), FindInstanceArgs{InstanceID: "inst-c"})
	if err != nil {
		t.Fatalf("FindInstanceActivity returned error: %v", err)
	}
	if result.Success || !strings.Contains(result.Error, `no configured data hall has instance "inst-c" (asked dh1, dh2)`) {
		t.Fatalf("result = %+v, want the unknown instance miss", result)
	}
}

func TestFindMachineReportsAMachineNoHallHas(t *testing.T) {
	a := &activities{halls: []dataHallEntry{
		{cluster: "dh1", client: fakeClient(t, "fm-a")},
		{cluster: "dh2", client: fakeClient(t, "fm-b")},
	}}
	result, err := a.FindMachineActivity(t.Context(), FindMachineArgs{MachineID: "fm-c"})
	if err != nil {
		t.Fatalf("FindMachineActivity returned error: %v", err)
	}
	if result.Success || !strings.Contains(result.Error, `no configured data hall has machine "fm-c" (asked dh1, dh2)`) {
		t.Fatalf("result = %+v, want the unknown machine miss", result)
	}
}

// A hall that fails may be the one that has the machine, so a miss in the
// other halls is not proof that the machine does not exist.
func TestFindMachineFailsWhenAHallCannotAnswerAndNoHallHasTheMachine(t *testing.T) {
	brokenClient := failingClient(t, http.StatusInternalServerError)
	a := &activities{halls: []dataHallEntry{
		{cluster: "dh1", client: brokenClient},
		{cluster: "dh2", client: fakeClient(t, "fm-b")},
	}}
	if _, err := a.FindMachineActivity(t.Context(), FindMachineArgs{MachineID: "fm-c"}); err == nil || !strings.Contains(err.Error(), `data hall "dh1"`) {
		t.Fatalf("error = %v, want the dh1 failure", err)
	}
	result, err := a.FindMachineActivity(t.Context(), FindMachineArgs{MachineID: "fm-b"})
	if err != nil || !result.Success || result.Cluster != "dh2" {
		t.Fatalf("result = %+v, error = %v, want fm-b found in dh2 despite the dh1 failure", result, err)
	}
}

// A 403 does not clear on a retry, so the lookup fails at once.
func TestFindMachineDoesNotRetryWhenEveryFailureIsForbidden(t *testing.T) {
	a := &activities{halls: []dataHallEntry{
		{cluster: "dh1", client: failingClient(t, http.StatusForbidden)},
		{cluster: "dh2", client: fakeClient(t, "fm-b")},
	}}
	_, err := a.FindMachineActivity(t.Context(), FindMachineArgs{MachineID: "fm-c"})
	var appErr interface{ NonRetryable() bool }
	if !errors.As(err, &appErr) || !appErr.NonRetryable() {
		t.Fatalf("error = %v, want a non-retryable error", err)
	}
}

// failingClient answers every machine read with the given status.
func failingClient(t *testing.T, status int) *client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"t","expires_in":3600,"token_type":"Bearer"}`)
			return
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return newClient(&resolvedRESTConfig{
		RESTBaseURL:    srv.URL,
		Org:            "test",
		RequestTimeout: 5 * time.Second,
	}, testTokenSource(t, srv.URL+"/token"))
}
