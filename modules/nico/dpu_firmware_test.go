// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
)

func TestDpuReprovisionRequestContract(t *testing.T) {
	for _, tt := range []struct {
		name         string
		mode         string
		acknowledge  bool
		responseCode int
		wantError    bool
	}{
		{name: "set unassigned", mode: dpuReprovisionSet, responseCode: http.StatusAccepted},
		{name: "set assigned with approval", mode: dpuReprovisionSet, acknowledge: true, responseCode: http.StatusAccepted},
		{name: "clear pending", mode: dpuReprovisionClear, responseCode: http.StatusAccepted},
		{name: "NICo rejects missing host update alert", mode: dpuReprovisionSet, responseCode: http.StatusBadRequest, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			c := restClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPatch || r.URL.Path != "/v2/org/test/nico/machine/host-1/dpu/reprovision" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode request: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				want := map[string]any{"mode": tt.mode}
				if tt.acknowledge {
					want["acknowledgeAttachedInstance"] = true
				}
				if !reflect.DeepEqual(body, want) {
					t.Errorf("request body = %#v, want %#v", body, want)
				}
				w.WriteHeader(tt.responseCode)
			})

			err := c.RequestDpuReprovision(context.Background(), "host-1", tt.mode, tt.acknowledge)
			if (err != nil) != tt.wantError {
				t.Errorf("RequestDpuReprovision() error = %v, wantError %v", err, tt.wantError)
			}
			if calls != 1 {
				t.Errorf("requests = %d, want 1", calls)
			}
		})
	}
}

func TestDpuReprovisionInvalidModeDoesNotSubmit(t *testing.T) {
	calls := 0
	c := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusAccepted)
	})
	for _, tt := range []struct{ machineID, mode string }{
		{machineID: "", mode: dpuReprovisionSet},
		{machineID: "machine-1", mode: "Restart"},
	} {
		if err := c.RequestDpuReprovision(context.Background(), tt.machineID, tt.mode, false); err == nil {
			t.Errorf("RequestDpuReprovision(%q, %q) succeeded", tt.machineID, tt.mode)
		}
	}
	if calls != 0 {
		t.Errorf("requests = %d, want 0", calls)
	}
}

func TestInstancePendingUpdateIsExposed(t *testing.T) {
	var instance Instance
	if err := json.Unmarshal([]byte(`{"id":"instance-1","isUpdatePending":true}`), &instance); err != nil {
		t.Fatal(err)
	}
	if !instance.IsUpdatePending {
		t.Fatal("isUpdatePending was not decoded")
	}
	if got := instance.Attrs()["is_update_pending"]; got == nil {
		t.Fatal("is_update_pending was not exposed to Starlark")
	}
}

func TestDpuReprovisionActivityUsesVerifiedTarget(t *testing.T) {
	for _, tt := range []struct {
		name        string
		enabled     bool
		noREST      bool
		mode        string
		dpuHostID   string
		assigned    bool
		approve     bool
		wantError   string
		wantPatch   bool
		status      int
		readStatus  int
		wantOutcome string
		wantStage   string
	}{
		{name: "REST transport required", wantOutcome: "configuration_failure", wantStage: "configuration", noREST: true, enabled: true, mode: dpuReprovisionSet, wantError: "REST client not configured"},
		{name: "disabled before any call", wantOutcome: "rejected", wantStage: "preflight", mode: dpuReprovisionSet, dpuHostID: "host-1", wantError: "disabled"},
		{name: "failed read prevents submission", wantOutcome: "preflight_failure", wantStage: "preflight", enabled: true, mode: dpuReprovisionSet, readStatus: http.StatusInternalServerError, wantError: "500"},
		{name: "wrong DPU relation", wantOutcome: "rejected", wantStage: "preflight", enabled: true, mode: dpuReprovisionSet, dpuHostID: "other-host", wantError: "host relation"},
		{name: "assigned without approval", wantOutcome: "rejected", wantStage: "preflight", enabled: true, mode: dpuReprovisionSet, dpuHostID: "host-1", assigned: true, wantError: "attached instance requires"},
		{name: "assigned with matching approval", wantOutcome: "accepted", wantStage: "submission", enabled: true, mode: dpuReprovisionSet, dpuHostID: "host-1", assigned: true, approve: true, wantPatch: true},
		{name: "valid Set", wantOutcome: "accepted", wantStage: "submission", enabled: true, mode: dpuReprovisionSet, dpuHostID: "host-1", wantPatch: true},
		{name: "ambiguous Set failure", enabled: true, mode: dpuReprovisionSet, dpuHostID: "host-1", status: 500, wantError: "500", wantPatch: true, wantOutcome: "ambiguous_failure", wantStage: "submission"},
		{name: "definite Set rejection", enabled: true, mode: dpuReprovisionSet, dpuHostID: "host-1", status: 403, wantError: "403", wantPatch: true, wantOutcome: "rejected", wantStage: "submission"},
		{name: "invalid mode", enabled: true, mode: "unexpected-mode", wantError: "Set or Clear", wantOutcome: "rejected", wantStage: "preflight"},
		{name: "valid Clear", wantOutcome: "accepted", wantStage: "submission", enabled: true, mode: dpuReprovisionClear, dpuHostID: "host-1", wantPatch: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			patched := false
			rest := restClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v2/org/test/nico/machine/host-1":
					if tt.readStatus != 0 {
						w.WriteHeader(tt.readStatus)
						return
					}
					host := dpuTestHost()
					if tt.assigned {
						host = dpuTestAssignedHost()
					}
					if err := json.NewEncoder(w).Encode(host); err != nil {
						t.Errorf("encode host: %v", err)
					}
				case "/v2/org/test/nico/dpu/dpu-1":
					dpu := dpuTestMachine()
					dpu.HostMachineID = tt.dpuHostID
					if err := json.NewEncoder(w).Encode(dpu); err != nil {
						t.Errorf("encode DPU: %v", err)
					}
				case "/v2/org/test/nico/machine/host-1/dpu/reprovision":
					patched = true
					if r.Method != http.MethodPatch {
						t.Errorf("method = %s, want PATCH", r.Method)
					}
					var body DpuReprovisionRequest
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("decode reprovision request: %v", err)
					}
					if body.Mode != tt.mode || body.AcknowledgeAttachedInstance != tt.approve || body.UpdateFirmware {
						t.Errorf("reprovision request = %#v", body)
					}
					if tt.status != 0 {
						w.WriteHeader(tt.status)
					} else {
						w.WriteHeader(http.StatusAccepted)
					}
				default:
					t.Errorf("unexpected NICo request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			reader, meter := dpuMetricReader(t)
			counter, err := meter.Int64Counter("maestro_nico_dpu_reprovision_requests_total")
			if err != nil {
				t.Fatal(err)
			}
			if tt.noREST {
				rest = nil
			}
			a := &activities{metrics: nicoActivityMetrics{dpuReprovisionRequests: counter}, dpuRemediationEnabled: tt.enabled, halls: []dataHallEntry{{cluster: "dh1", client: rest}}}
			target := dpuTestRequest()
			if tt.approve {
				target.ExpectedInstanceID = "instance-1"
				target.ExpectedTenantID = "tenant-1"
				target.AcknowledgeAttachedInstance = true
			}
			result, err := executeTestActivity(t, a.DpuReprovisionActivity, DpuReprovisionArgs{
				DataHall: "dh1", DpuTargetRequest: target, Mode: tt.mode,
			})
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("DpuReprovisionActivity error = %v, want %q", err, tt.wantError)
				}
			} else if err != nil || result == nil || result.DpuMachineID != "dpu-1" || result.Mode != tt.mode || result.SiteID != dpuTestSiteID || result.SubmittedAt.IsZero() || result.AcceptedAt.Before(result.SubmittedAt) {
				t.Fatalf("DpuReprovisionActivity result = %#v, error = %v", result, err)
			}
			assertDpuCounter(t, reader, "maestro_nico_dpu_reprovision_requests_total", map[string]string{"mode": dpuReprovisionModeLabel(tt.mode), "outcome": tt.wantOutcome, "stage": tt.wantStage})
			if patched != tt.wantPatch {
				t.Errorf("PATCH sent = %t, want %t", patched, tt.wantPatch)
			}
		})
	}
}

func TestDpuReprovisionBindingsPreserveTargetAndAcknowledgement(t *testing.T) {
	for _, tt := range []struct {
		name     string
		call     string
		wantMode string
		wantAck  bool
	}{
		{name: "set unassigned", call: `nico.dpu_reprovision_set("dh-direct", "host-1", "dpu-1", incident_key="incident-1")`, wantMode: dpuReprovisionSet},
		{name: "clear assigned", call: `nico.dpu_reprovision_clear("dh-direct", "host-1", "dpu-1", site_id="site-1", expected_instance_id="instance-1", expected_tenant_id="tenant-1", acknowledge_attached_instance=True)`, wantMode: dpuReprovisionClear, wantAck: true},
		{name: "set assigned", call: `nico.dpu_reprovision_set("dh-direct", "host-1", "dpu-1", site_id="site-1", expected_instance_id="instance-1", expected_tenant_id="tenant-1", acknowledge_attached_instance=True)`, wantMode: dpuReprovisionSet, wantAck: true},
		{name: "clear unassigned", call: `nico.dpu_reprovision_clear("dh-direct", "host-1", "dpu-1")`, wantMode: dpuReprovisionClear},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mod := newRoutingModule(t)
			var got DpuReprovisionArgs
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(func(_ context.Context, args DpuReprovisionArgs) (*DpuReprovisionResult, error) {
				got = args
				return &DpuReprovisionResult{Cluster: args.DataHall, HostMachineID: args.HostMachineID, DpuMachineID: args.DpuMachineID, Mode: args.Mode}, nil
			}, activity.RegisterOptions{Name: "nico/dpu_reprovision"})
			if err := runRoutingScript(t, mod, env, tt.call); err != nil {
				t.Fatalf("binding failed: %v", err)
			}
			if got.DataHall != "dh-direct" || got.HostMachineID != "host-1" || got.DpuMachineID != "dpu-1" || got.Mode != tt.wantMode || got.AcknowledgeAttachedInstance != tt.wantAck {
				t.Errorf("activity args = %#v", got)
			}
			if tt.name == "set unassigned" && got.IncidentKey != "incident-1" {
				t.Fatalf("incident correlation lost: %#v", got)
			}
			if tt.wantAck && (got.SiteID != "site-1" || got.ExpectedInstanceID != "instance-1" || got.ExpectedTenantID != "tenant-1") {
				t.Errorf("approved target args = %#v", got.DpuTargetRequest)
			}
		})
	}
}

func TestDpuReprovisionBindingsDoNotRetryAmbiguousSubmission(t *testing.T) {
	for _, binding := range []string{"dpu_reprovision_set", "dpu_reprovision_clear"} {
		t.Run(binding, func(t *testing.T) {
			mod := newRoutingModule(t)
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			calls := 0
			env.RegisterActivityWithOptions(func(_ context.Context, _ DpuReprovisionArgs) (*DpuReprovisionResult, error) {
				calls++
				return nil, temporal.NewTimeoutError(enums.TIMEOUT_TYPE_START_TO_CLOSE, nil)
			}, activity.RegisterOptions{Name: "nico/dpu_reprovision"})
			if err := runRoutingScript(t, mod, env, `nico.`+binding+`("dh-direct", "host-1", "dpu-1")`); err == nil || !strings.Contains(err.Error(), "StartToClose") {
				t.Fatalf("workflow error = %v, want activity timeout", err)
			}
			if calls != 1 {
				t.Fatalf("activity attempts = %d, want 1", calls)
			}
		})
	}
}
