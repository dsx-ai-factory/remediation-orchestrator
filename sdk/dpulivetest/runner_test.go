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
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/mqtt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dpurecovery"
)

func fixtureConfig() Config {
	c := Config{ApprovalReference: "test-owner-approval", ApprovedUntil: time.Now().Add(time.Hour), DeploymentRevision: "fixture-revision", TemporalAddress: "localhost:7233", TemporalNamespace: "default", WorkflowMode: "single", DatabaseEnv: "TEST_DPU_DATABASE", MQTTBroker: "tcp://localhost:1883", Adapter: []string{"fixture-adapter"}, Timeout: "30s", PollInterval: "1s"}
	for _, action := range []string{"restart", "firmware"} {
		for _, scenario := range scenarios {
			c.Cases = append(c.Cases, fixtureCase(action, scenario))
		}
	}
	c.Cases = append(c.Cases, fixtureCase("firmware", "wrong_version"))
	return c
}

func fixtureCase(action, scenario string) Case {
	c := Case{Action: action, Scenario: scenario, DataHall: "test-hall", SiteID: "11111111-1111-4111-8111-111111111111", HostID: "host-1", DpuIDs: []string{"dpu-1"}, TenantID: "default", TenantUUID: "00000000-0000-0000-0000-000000000001", Script: "repair.star", Entrypoint: "repair", NICoModule: "nico", ContractReference: "test-contract", ReadyStates: []string{"Ready"}, HostReadyStates: []string{"Ready"}, DownStates: []string{"Down"}, HealthSource: "test-health", RequiredProbes: []string{"network-ready"}, StableFor: "2s", MaxHealthAge: "3s"}
	if action == "firmware" {
		c.ExpectedVersions = map[string]string{"nic": "approved-version"}
	}
	return c
}

type fakeBackend struct {
	cfg               Config
	tc                Case
	ops               []string
	published         int
	injected, resumed bool
	fault             string
	inspectCounts     map[string]int
	mainID, incident  string
}

func (b *fakeBackend) Adapter(_ context.Context, r AdapterRequest) (Snapshot, error) {
	b.ops = append(b.ops, r.Operation)
	s := Snapshot{Revision: b.cfg.DeploymentRevision, DataHall: b.tc.DataHall, SiteID: b.tc.SiteID, HostID: b.tc.HostID, DpuIDs: b.tc.DpuIDs, ObservedAt: time.Now().UTC(), Protected: true, Enabled: true}
	switch r.Operation {
	case "prepare":
		at := time.Now().UTC()
		event := mqtt.MachineStateEvent{HostMachineID: b.tc.HostID, Timestamp: at, ManagedHostState: mqtt.ManagedHostState{State: "failed", ComponentMachineID: b.tc.DpuIDs[0], Details: mqtt.MachineStateDetails{FailedAt: &at}}}
		s.Event, _ = json.Marshal(event)
		if b.tc.Scenario == "assigned" {
			s.Assigned = true
		}
		if b.tc.Scenario == "disabled" {
			s.Enabled = false
		}
		if b.tc.Scenario == "stale" {
			s.Ready = true
		}
		if b.fault == "target" {
			s.HostID = "foreign-host"
		}
	case "inject":
		b.injected = true
		s.BeforeID = "old-instance"
	case "resume":
		b.resumed = true
		s.BeforeID = "old-instance"
		s.AfterID = "new-instance"
		if b.fault == "no-disruption" {
			s.AfterID = s.BeforeID
		}
	case "observe":
		s.Ready = true
		s.UpstreamAccepted = b.tc.disruptive()
		if b.fault == "assigned-after" {
			s.Assigned = true
		}
		if b.fault == "unprotected-after" {
			s.Protected = false
		}
		if b.fault == "barrier-target" && b.published > 2 {
			s.HostID = "foreign-host"
		}
		if b.tc.disruptive() && b.tc.Action == "restart" {
			s.PowerSubmissions = 1
		} else if b.tc.disruptive() {
			s.FirmwareSubmissions = 1
		}
		if b.fault == "duplicate" {
			s.PowerSubmissions++
		}
	case "cleanup":
		if b.fault == "cleanup" {
			return s, errors.New("fixture cleanup failed")
		}
	}
	return s, nil
}

func (b *fakeBackend) Publish(_ context.Context, _ string, payload []byte, _ bool) error {
	b.published++
	if b.mainID == "" {
		event, err := mqtt.ParseMachineStateEvent(payload)
		if err != nil {
			return err
		}
		b.incident, err = event.FailureIncidentKey()
		if err != nil {
			return err
		}
		b.mainID, err = physicalWorkflowID(b.cfg, b.tc, b.incident)
		return err
	}
	return nil
}

func (b *fakeBackend) Inspect(_ context.Context, _ Case, id string) (History, error) {
	if b.inspectCounts == nil {
		b.inspectCounts = map[string]int{}
	}
	b.inspectCounts[id]++
	n := b.inspectCounts[id]
	if n == 1 {
		return History{}, nil
	}
	h := History{Started: true, RunID: "run-1", Accepted: 1, ActionSchedules: 1, MaxAttempt: 1, WorkerIdentity: "worker-1"}
	if id == b.mainID && (b.tc.resilient() || b.tc.Scenario == "nico_failure") && !b.injected {
		return h, nil
	}
	h.Closed = true
	h.Completed = true
	h.Completions = 1
	if b.resumed {
		h.WorkerIdentity = "worker-2"
	}
	if id == b.mainID && !b.tc.success() {
		h.Completions = 0
		h.Completed = b.tc.Scenario == "stale"
		h.Failed = !h.Completed
		reasons := map[string]string{"assigned": "attached instance", "disabled": "disabled", "nico_failure": "read_failure", "wrong_version": "version_mismatch", "ambiguous": "ambiguous response", "unsuccessful_recovery": "down_transition_not_observed reprovision_pending"}
		h.Failure = reasons[b.tc.Scenario]
		if !b.tc.disruptive() {
			h.Accepted = 0
			h.ActionSchedules = 0
		}
	}
	// The barrier is inspected only after observe. Its newly published event
	// must complete without any action or claim-completion activity.
	if id != b.mainID {
		h.ActionSchedules = 0
		h.Completions = 0
		h.Accepted = 0
	} else {
		h.Evidence = &dpurecovery.Result{IncidentKey: b.incident}
	}
	return h, nil
}

func (b *fakeBackend) Claim(_ context.Context, _ Case) (ClaimState, error) {
	if b.published == 0 || !b.tc.disruptive() {
		return ClaimState{}, nil
	}
	if b.fault == "lost-owner" {
		return ClaimState{Found: true, WorkflowID: "foreign-owner", RunID: "foreign-run", Incident: "foreign-incident"}, nil
	}
	// RunCase learns its workflow/incident from the published event. Capture
	// them through the adapter request after action acceptance.
	c := ClaimState{Found: true, Identity: b.tc.DataHall + "/" + b.tc.SiteID}
	if !b.tc.success() || ((b.tc.resilient() || b.tc.Scenario == "nico_failure") && !b.resumed) {
		c.WorkflowID = b.mainID
		c.RunID = "run-1"
		c.Incident = b.incident
	} else {
		c.CompletedWorkflowID = b.mainID
		c.CompletedRunID = "run-1"
		c.CompletedIncident = b.incident
	}
	return c, nil
}

func TestAcceptanceRefusesIncompleteOrExpiredPlans(t *testing.T) {
	for _, fault := range []string{"expired", "missing-case", "baseline", "unknown-mode"} {
		t.Run(fault, func(t *testing.T) {
			c := fixtureConfig()
			switch fault {
			case "expired":
				c.ApprovedUntil = time.Now().Add(-time.Hour)
			case "missing-case":
				c.Cases = c.Cases[:len(c.Cases)-1]
			case "baseline":
				c.Cases[len(c.Cases)-1].ExpectedVersions = nil
			case "unknown-mode":
				c.WorkflowMode = "unknown"
			}
			b := &fakeBackend{cfg: c, tc: c.Cases[0]}
			report, err := RunCase(t.Context(), c, c.Cases[0], b)
			if err == nil || report.Passed || len(b.ops) > 0 || b.published > 0 {
				t.Fatalf("invalid plan invoked adapter or published event: error=%v ops=%v publishes=%d", err, b.ops, b.published)
			}
		})
	}
}

func TestAcceptanceDisruptionAndClaimContinuity(t *testing.T) {
	for _, action := range []string{"restart", "firmware"} {
		for _, scenario := range []string{"duplicates", "worker_failover", "mqtt_reconnect", "deployment_restart"} {
			t.Run(action+"/"+scenario, func(t *testing.T) {
				cfg := fixtureConfig()
				tc := fixtureCase(action, scenario)
				b := &fakeBackend{cfg: cfg, tc: tc}
				report, err := RunCase(t.Context(), cfg, tc, b)
				if err != nil || !report.Passed {
					t.Fatalf("acceptance failed: %v", err)
				}
				if tc.resilient() && (!b.injected || !b.resumed) {
					t.Fatalf("resilience did not inject and resume: %v", b.ops)
				}
				if !report.Barrier.Completed || report.Barrier.ActionSchedules != 0 {
					t.Fatal("missing restored-subscription barrier")
				}
				if b.ops[len(b.ops)-1] != "cleanup" {
					t.Fatalf("cleanup omitted: %v", b.ops)
				}
			})
		}
	}
}

func TestAcceptanceFailsWithoutIndependentEvidence(t *testing.T) {
	for _, fault := range []string{"target", "duplicate", "lost-owner", "no-disruption", "cleanup", "assigned-after", "barrier-target"} {
		t.Run(fault, func(t *testing.T) {
			cfg := fixtureConfig()
			tc := fixtureCase("restart", "worker_failover")
			b := &fakeBackend{cfg: cfg, tc: tc, fault: fault}
			report, err := RunCase(t.Context(), cfg, tc, b)
			if err == nil || report.Passed {
				t.Fatal("invalid evidence passed")
			}
			if !slices.Contains(b.ops, "cleanup") {
				t.Fatal("injection cleanup not attempted")
			}
			if fault == "target" && b.published != 0 {
				t.Fatal("published event for mismatched target")
			}
		})
	}
}

func TestCaseCannotEscapeApprovedTarget(t *testing.T) {
	cfg := fixtureConfig()
	tc := cfg.Cases[0]
	tc.HostID = "other-host"
	b := &fakeBackend{cfg: cfg, tc: tc}
	_, err := RunCase(context.Background(), cfg, tc, b)
	if err == nil || b.published != 0 || len(b.ops) > 0 {
		t.Fatal("unapproved target invoked environment adapter")
	}
}

func TestEveryLiveScenarioRunsItsAssertions(t *testing.T) {
	cfg := fixtureConfig()
	for _, tc := range cfg.Cases {
		t.Run(tc.ID(), func(t *testing.T) {
			b := &fakeBackend{cfg: cfg, tc: tc}
			report, err := RunCase(t.Context(), cfg, tc, b)
			if err != nil || !report.Passed {
				t.Fatalf("scenario failed: %v; ops=%v", err, b.ops)
			}
		})
	}
}

func TestDisruptiveFailureRequiresProtectedUnassignedTarget(t *testing.T) {
	for _, action := range []string{"restart", "firmware"} {
		cases := []string{"ambiguous", "nico_failure", "unsuccessful_recovery"}
		if action == "firmware" {
			cases = append(cases, "wrong_version")
		}
		for _, scenario := range cases {
			for _, fault := range []string{"assigned-after", "unprotected-after"} {
				t.Run(action+"/"+scenario+"/"+fault, func(t *testing.T) {
					cfg := fixtureConfig()
					tc := fixtureCase(action, scenario)
					b := &fakeBackend{cfg: cfg, tc: tc, fault: fault}
					report, err := RunCase(t.Context(), cfg, tc, b)
					if err == nil || report.Passed {
						t.Fatal("unsafe failed remediation passed")
					}
					if !strings.Contains(err.Error(), "allocation protection") {
						t.Fatalf("failed without the safety invariant: %v", err)
					}
					if !slices.Contains(b.ops, "cleanup") {
						t.Fatal("unsafe failed remediation omitted cleanup")
					}
				})
			}
		}
	}
}
