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
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/mqtt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// AdapterRequest scopes setup and injection to the case and the actual workflow
// owner. Cleanup restores test infrastructure, never a quarantined host claim.
type AdapterRequest struct {
	Operation      string `json:"operation"`
	Case           Case   `json:"case"`
	WorkflowID     string `json:"workflow_id,omitempty"`
	RunID          string `json:"run_id,omitempty"`
	Incident       string `json:"incident,omitempty"`
	WorkerIdentity string `json:"worker_identity,omitempty"`
}

// Snapshot supplies independent site evidence rather than counting accepted
// Temporal activities as proof of NICo submissions or healthy hardware.
type Snapshot struct {
	UpstreamAccepted    bool            `json:"upstream_accepted,omitempty"`
	FixtureFaults       []string        `json:"fixture_faults,omitempty"`
	DispatchAttempts    int             `json:"dispatch_attempts,omitempty"`
	Revision            string          `json:"revision"`
	DataHall            string          `json:"data_hall"`
	SiteID              string          `json:"site_id"`
	HostID              string          `json:"host_id"`
	DpuIDs              []string        `json:"dpu_ids"`
	ObservedAt          time.Time       `json:"observed_at"`
	Assigned            bool            `json:"assigned"`
	Protected           bool            `json:"protected"`
	Enabled             bool            `json:"enabled"`
	Ready               bool            `json:"ready"`
	PowerSubmissions    int             `json:"power_submissions"`
	FirmwareSubmissions int             `json:"firmware_submissions"`
	Event               json.RawMessage `json:"event,omitempty"`
	BeforeID            string          `json:"before_id,omitempty"`
	AfterID             string          `json:"after_id,omitempty"`
}

// ClaimState keeps both active and completed ownership in the evidence, so a
// released foreign reservation cannot masquerade as recovery of this incident.
type ClaimState struct {
	Found                                                  bool
	WorkflowID, RunID, Incident                            string
	Identity                                               string
	CompletedWorkflowID, CompletedRunID, CompletedIncident string
	Attempts                                               int
	CooldownUntil                                          *time.Time
}

// Backend separates environment access from assertions so CI can exercise
// destructive-case sequencing without credentials or a live target.
type Backend interface {
	Adapter(context.Context, AdapterRequest) (Snapshot, error)
	Publish(context.Context, string, []byte, bool) error
	Inspect(context.Context, Case, string) (History, error)
	Claim(context.Context, Case) (ClaimState, error)
}

// Report preserves identities, action audit deltas and recovery observations
// without copying connection credentials or raw workflow configuration history.
type Report struct {
	Case                        string
	Revision                    string
	ApprovalReference           string
	StartedAt, FinishedAt       time.Time
	WorkflowID, RunID, Incident string
	Before, After               Snapshot
	Disruption, Resumed         Snapshot
	Claim                       ClaimState
	History                     History
	Barrier                     History
	Passed                      bool
	Error                       string
	CleanupError                string
}

// RunCase fails if the test loses ownership or cannot prove the requested
// disruption occurred. It never retries a failed test or clears host claims.
func RunCase(ctx context.Context, cfg Config, tc Case, b Backend) (report Report, resultErr error) {
	report = Report{Case: tc.ID(), Revision: cfg.DeploymentRevision, ApprovalReference: cfg.ApprovalReference, StartedAt: time.Now().UTC()}
	request := AdapterRequest{Case: tc}
	prepared := false
	defer func() {
		if prepared {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
			defer cancel()
			request.Operation = "cleanup"
			if _, err := b.Adapter(cleanupCtx, request); err != nil {
				report.CleanupError = "site adapter cleanup failed"
				resultErr = errors.Join(resultErr, errors.New(report.CleanupError))
			}
		}
		report.FinishedAt = time.Now().UTC()
		report.Passed = resultErr == nil
		if resultErr != nil {
			report.Error = resultErr.Error()
		}
	}()
	if err := cfg.Validate(time.Now()); err != nil {
		return report, err
	}
	approved := false
	for _, allowed := range cfg.Cases {
		if reflect.DeepEqual(allowed, tc) {
			approved = true
		}
	}
	if !approved {
		return report, errors.New("case target is not in the approved manifest")
	}
	initial, err := b.Claim(ctx, tc)
	if err != nil {
		return report, err
	}
	if initial.WorkflowID != "" || (initial.CooldownUntil != nil && initial.CooldownUntil.After(time.Now())) {
		return report, errors.New("target has a held claim or active cooldown; operator review required")
	}
	prepared = true
	request.Operation = "prepare"
	report.Before, err = b.Adapter(ctx, request)
	if err != nil {
		return report, err
	}
	if err = checkSnapshot(cfg, tc, report.Before); err != nil {
		return report, err
	}
	if tc.Scenario == "assigned" {
		if !report.Before.Assigned {
			return report, errors.New("assigned rejection case has no test instance")
		}
	} else if report.Before.Assigned {
		return report, errors.New("test target is assigned")
	}
	if tc.disruptive() && (!report.Before.Protected || !report.Before.Enabled) {
		return report, errors.New("unassigned target must be allocation-protected and remediation enabled")
	}
	if tc.Scenario == "disabled" && report.Before.Enabled {
		return report, errors.New("disabled case has remediation enabled")
	}
	if tc.Scenario == "stale" && !report.Before.Ready {
		return report, errors.New("stale case requires authoritative ready state")
	}
	event, err := mqtt.ParseMachineStateEvent(report.Before.Event)
	if err != nil {
		return report, err
	}
	if event.HostMachineID != tc.HostID || !slices.Contains(tc.DpuIDs, event.ManagedHostState.ComponentMachineID) {
		return report, errors.New("event target differs from approved host/DPU scope")
	}
	report.Incident, err = event.FailureIncidentKey()
	if err != nil {
		return report, err
	}
	report.WorkflowID, err = physicalWorkflowID(cfg, tc, report.Incident)
	if err != nil {
		return report, err
	}
	request.WorkflowID, request.Incident = report.WorkflowID, report.Incident
	existing, err := b.Inspect(ctx, tc, report.WorkflowID)
	if err != nil {
		return report, err
	}
	if existing.Started {
		return report, errors.New("incident already exists; test must use a fresh approved incident")
	}
	topic := "NICO/v1/machine/" + tc.HostID + "/state"
	if !cfg.ApprovedUntil.After(time.Now()) {
		return report, errors.New("approval expired during preparation")
	}
	if err = b.Publish(ctx, topic, report.Before.Event, false); err != nil {
		return report, err
	}
	if tc.Scenario == "duplicates" {
		for i := 0; i < 6; i++ {
			event.Timestamp = event.Timestamp.Add(time.Duration(i-3) * time.Second)
			payload, marshalErr := json.Marshal(event)
			if marshalErr != nil {
				return report, marshalErr
			}
			if err = b.Publish(ctx, topic, payload, false); err != nil {
				return report, err
			}
		}
	}
	if tc.resilient() || tc.Scenario == "nico_failure" {
		running, waitErr := waitHistory(ctx, cfg, tc, b, report.WorkflowID, func(h History) bool {
			return (h.Accepted > 0 && (tc.Scenario != "worker_failover" || h.WorkerIdentity != "")) || h.Closed
		})
		if waitErr != nil {
			return report, waitErr
		}
		report.RunID = running.RunID
		request.RunID, request.WorkerIdentity = running.RunID, running.WorkerIdentity
		if running.Closed || running.Accepted != 1 {
			return report, errors.New("workflow finished before injection; no in-flight resilience coverage")
		}
		held, claimErr := b.Claim(ctx, tc)
		if claimErr != nil {
			return report, claimErr
		}
		if held.WorkflowID != report.WorkflowID || held.RunID != report.RunID || held.Incident != report.Incident {
			return report, errors.New("injection requires this run's active durable claim")
		}
		if !cfg.ApprovedUntil.After(time.Now()) {
			return report, errors.New("approval expired before fault injection")
		}
		request.Operation = "inject"
		disruption, injectErr := b.Adapter(ctx, request)
		report.Disruption = disruption
		if injectErr != nil {
			return report, injectErr
		}
		if err = checkSnapshot(cfg, tc, disruption); err != nil {
			return report, err
		}
		if tc.resilient() {
			if err = b.Publish(ctx, topic, report.Before.Event, true); err != nil {
				return report, err
			}
			request.Operation = "resume"
			resumed, resumeErr := b.Adapter(ctx, request)
			report.Resumed = resumed
			if resumeErr != nil {
				return report, resumeErr
			}
			if err = checkSnapshot(cfg, tc, resumed); err != nil {
				return report, err
			}
			if disruption.BeforeID == "" || resumed.BeforeID != disruption.BeforeID || resumed.AfterID == "" || resumed.AfterID == resumed.BeforeID {
				return report, errors.New("adapter did not prove a changed worker, connection or deployment instance")
			}
			afterClaim, claimErr := b.Claim(ctx, tc)
			if claimErr != nil {
				return report, claimErr
			}
			// Completion can race resume. Either the original owner or its verified
			// completion must survive; a different owner never satisfies the check.
			if !claimOwnedOrCompleted(afterClaim, report.WorkflowID, report.RunID, report.Incident) {
				return report, errors.New("claim ownership was lost during disruption")
			}
		}
	}
	report.History, err = waitHistory(ctx, cfg, tc, b, report.WorkflowID, func(h History) bool { return h.Closed })
	if err != nil {
		return report, err
	}
	if report.RunID != "" && report.RunID != report.History.RunID {
		return report, errors.New("workflow was replaced by a different run")
	}
	if tc.Scenario == "worker_failover" && report.History.WorkerIdentity == request.WorkerIdentity {
		return report, errors.New("recovery reads did not move to a different worker")
	}
	report.RunID = report.History.RunID
	request.RunID = report.RunID
	report.Claim, err = b.Claim(ctx, tc)
	if err != nil {
		return report, err
	}
	request.Operation = "observe"
	report.After, err = b.Adapter(ctx, request)
	if err != nil {
		return report, err
	}
	if err = checkSnapshot(cfg, tc, report.After); err != nil {
		return report, err
	}
	if err = verifyCase(tc, report); err != nil {
		return report, err
	}
	if tc.success() && (tc.resilient() || tc.Scenario == "duplicates") {
		// A second, already-cleared incident is a dispatch barrier. Seeing its
		// workflow finish proves the restored subscription processes new input.
		event.Timestamp = time.Now().UTC()
		staleAt := event.ManagedHostState.Details.FailedAt.Add(-time.Hour)
		event.ManagedHostState.Details.FailedAt = &staleAt
		barrierIncident, incidentErr := event.FailureIncidentKey()
		if incidentErr != nil {
			return report, incidentErr
		}
		barrierID, idErr := physicalWorkflowID(cfg, tc, barrierIncident)
		if idErr != nil {
			return report, idErr
		}
		prior, inspectErr := b.Inspect(ctx, tc, barrierID)
		if inspectErr != nil {
			return report, inspectErr
		}
		if prior.Started {
			return report, errors.New("barrier incident already exists")
		}
		payload, marshalErr := json.Marshal(event)
		if marshalErr != nil {
			return report, marshalErr
		}
		if err = b.Publish(ctx, topic, payload, false); err != nil {
			return report, err
		}
		report.Barrier, err = waitHistory(ctx, cfg, tc, b, barrierID, func(h History) bool { return h.Closed })
		if err != nil {
			return report, err
		}
		if !report.Barrier.Completed || report.Barrier.ActionSchedules != 0 || report.Barrier.Completions != 0 {
			return report, errors.New("restored subscription did not suppress the already-cleared barrier")
		}
		request.Operation = "observe"
		report.After, err = b.Adapter(ctx, request)
		if err != nil {
			return report, err
		}
		if err = checkSnapshot(cfg, tc, report.After); err != nil {
			return report, err
		}
		report.Claim, err = b.Claim(ctx, tc)
		if err != nil {
			return report, err
		}
		report.History, err = b.Inspect(ctx, tc, report.WorkflowID)
		if err != nil {
			return report, err
		}
		if err = checkSnapshot(cfg, tc, report.After); err != nil {
			return report, err
		}
		if err = verifyCase(tc, report); err != nil {
			return report, err
		}
	}
	return report, nil
}

func checkSnapshot(cfg Config, tc Case, s Snapshot) error {
	a, b := slices.Clone(s.DpuIDs), slices.Clone(tc.DpuIDs)
	slices.Sort(a)
	slices.Sort(b)
	if s.Revision != cfg.DeploymentRevision || s.HostID != tc.HostID || s.DataHall != tc.DataHall || s.SiteID != tc.SiteID || !slices.Equal(a, b) {
		return errors.New("site snapshot revision or scope differs from approved manifest")
	}
	if s.ObservedAt.IsZero() || time.Since(s.ObservedAt) > 30*time.Second || s.ObservedAt.After(time.Now().Add(time.Second)) {
		return errors.New("site snapshot is missing, stale or future-dated")
	}
	if s.PowerSubmissions < 0 || s.FirmwareSubmissions < 0 {
		return errors.New("invalid NICo submission counters")
	}
	return nil
}

func waitHistory(ctx context.Context, cfg Config, tc Case, b Backend, id string, done func(History) bool) (History, error) {
	interval, err := time.ParseDuration(cfg.PollInterval)
	if err != nil || interval <= 0 {
		return History{}, fmt.Errorf("invalid poll interval %q", cfg.PollInterval)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		h, err := b.Inspect(ctx, tc, id)
		if err != nil {
			return h, err
		}
		if done(h) {
			return h, nil
		}
		select {
		case <-ctx.Done():
			return h, ctx.Err()
		case <-ticker.C:
		}
	}
}

func claimOwnedOrCompleted(c ClaimState, w, r, i string) bool {
	return c.Found && ((c.WorkflowID == w && c.RunID == r && c.Incident == i) || (c.WorkflowID == "" && c.CompletedWorkflowID == w && c.CompletedRunID == r && c.CompletedIncident == i))
}

func verifyCase(tc Case, r Report) error {
	if tc.disruptive() && (!r.After.Protected || r.After.Assigned) {
		return errors.New("disruptive remediation must retain allocation protection on an unassigned target")
	}
	if tc.Scenario == "ambiguous" && !r.After.UpstreamAccepted {
		return errors.New("ambiguous-response case did not prove upstream acceptance before response loss")
	}
	if r.After.DispatchAttempts-r.Before.DispatchAttempts > 1 {
		return errors.New("fixture observed a duplicate dispatch attempt")
	}
	power, firmware := r.After.PowerSubmissions-r.Before.PowerSubmissions, r.After.FirmwareSubmissions-r.Before.FirmwareSubmissions
	want := 0
	if tc.disruptive() {
		want = 1
	}
	if power < 0 || firmware < 0 || power+firmware != want || (tc.Action == "restart" && firmware != 0) || (tc.Action == "firmware" && power != 0) {
		return fmt.Errorf("NICo submission deltas power=%d firmware=%d; want %d %s action", power, firmware, want, tc.Action)
	}
	if r.History.ActionSchedules > 1 || r.History.MaxAttempt > 1 {
		return errors.New("action was automatically resubmitted or retried")
	}
	if tc.success() {
		if r.History.Evidence == nil || r.History.Evidence.IncidentKey != r.Incident {
			return errors.New("completion evidence belongs to another incident")
		}
		if !r.History.Completed || r.History.Completions != 1 || !r.After.Ready || !r.After.Protected || r.After.Assigned {
			return errors.New("success requires verified recovery, retained allocation protection and one claim completion")
		}
		if !claimOwnedOrCompleted(r.Claim, r.WorkflowID, r.RunID, r.Incident) || r.Claim.WorkflowID != "" {
			return errors.New("claim did not complete for the exact workflow/run/incident")
		}
	} else {
		if r.History.Completions != 0 {
			return errors.New("rejected/failed recovery completed a durable claim")
		}
		if tc.Scenario == "stale" {
			if !r.History.Completed || r.Claim.WorkflowID == r.WorkflowID {
				return errors.New("cleared failure was not suppressed")
			}
		} else if !r.History.Failed {
			return errors.New("failure scenario did not fail")
		}
		if tc.disruptive() && (r.Claim.WorkflowID != r.WorkflowID || r.Claim.RunID != r.RunID || r.Claim.Incident != r.Incident) {
			return errors.New("failed remediation did not retain the exact claim owner")
		}
		expected := ""
		switch tc.Scenario {
		case "wrong_version":
			expected = "version_mismatch"
		case "nico_failure":
			expected = "read_failure"
		case "disabled":
			expected = "disabled"
		case "assigned":
			expected = "attached"
		case "unsuccessful_recovery":
			if tc.Action == "restart" {
				expected = "down_transition_not_observed"
			} else {
				expected = "reprovision_pending"
			}
		}
		if expected != "" && !strings.Contains(r.History.Failure, expected) {
			return fmt.Errorf("workflow failed without expected reason %q", expected)
		}
	}
	return nil
}

func physicalWorkflowID(cfg Config, tc Case, incident string) (string, error) {
	executor := workflowexec.NewTenantExecutor(workflowexec.Mode(cfg.WorkflowMode))
	id, err := uuid.Parse(tc.TenantUUID)
	if err != nil {
		return "", err
	}
	ctx := tenantcontext.WithTenantIDInContext(context.Background(), tc.TenantID)
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, id.String())
	return executor.ResolveID(ctx, workflowexec.LogicalID(mqtt.MachineStateWorkflowID(tc.Script, tc.Entrypoint, incident)))
}
