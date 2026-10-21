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
	"fmt"
	"slices"
	"strings"
	"time"

	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/converter"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dpurecovery"
)

// History records only acceptance-relevant events, omitting configuration
// activities whose payloads can contain deployment credentials.
type History struct {
	SampleTimes                                        []time.Time
	Started, Closed, Completed, Failed                 bool
	RunID                                              string
	Failure                                            string
	ActionSchedules, Accepted, Completions, MaxAttempt int
	WorkerIdentity                                     string
	Samples                                            []nico.DpuRecoverySample
	Evidence                                           *dpurecovery.Result
}

func parseHistory(tc Case, id, runID string, events []*historypb.HistoryEvent) (History, error) {
	h := History{Started: true, RunID: runID}
	stable, err := time.ParseDuration(tc.StableFor)
	if err != nil || stable <= 0 {
		return h, fmt.Errorf("invalid stable duration %q", tc.StableFor)
	}
	age, err := time.ParseDuration(tc.MaxHealthAge)
	if err != nil || age <= 0 {
		return h, fmt.Errorf("invalid health age %q", tc.MaxHealthAge)
	}
	scheduled := map[int64]*historypb.ActivityTaskScheduledEventAttributes{}
	var receipt *nico.DpuReprovisionResult
	dc := converter.GetDefaultDataConverter()
	for _, e := range events {
		if a := e.GetActivityTaskScheduledEventAttributes(); a != nil {
			scheduled[e.GetEventId()] = a
			name := a.GetActivityType().GetName()
			if name == tc.NICoModule+"/dpu_power" || name == tc.NICoModule+"/dpu_reprovision" {
				h.ActionSchedules++
				if a.GetRetryPolicy().GetMaximumAttempts() != 1 {
					return h, fmt.Errorf("disruptive activity has an automatic retry policy")
				}
				var args nico.DpuReprovisionArgs
				if err := dc.FromPayloads(a.Input, &args); err != nil {
					return h, fmt.Errorf("decode disruptive activity arguments: %w", err)
				}
				if args.DataHall != tc.DataHall || args.HostMachineID != tc.HostID || args.SiteID != tc.SiteID || !slices.Contains(tc.DpuIDs, args.DpuMachineID) {
					return h, fmt.Errorf("disruptive activity targets another host, DPU, site or data hall")
				}
				if (tc.Action == "restart" && name != tc.NICoModule+"/dpu_power") || (tc.Action == "firmware" && (name != tc.NICoModule+"/dpu_reprovision" || args.Mode != "Set" || args.AcknowledgeAttachedInstance)) {
					return h, fmt.Errorf("workflow selected a different disruptive branch")
				}
			}
		}
		if a := e.GetActivityTaskStartedEventAttributes(); a != nil {
			name := scheduled[a.GetScheduledEventId()].GetActivityType().GetName()
			if name == tc.NICoModule+"/dpu_power" || name == tc.NICoModule+"/dpu_reprovision" {
				h.MaxAttempt = max(h.MaxAttempt, int(a.GetAttempt()))
			}
			if name == tc.NICoModule+"/read_dpu_recovery" {
				h.WorkerIdentity = a.GetIdentity()
			}
		}
		if a := e.GetActivityTaskCompletedEventAttributes(); a != nil {
			original := scheduled[a.GetScheduledEventId()]
			name := original.GetActivityType().GetName()
			switch name {
			case tc.NICoModule + "/dpu_power":
				var result nico.DpuPowerResult
				if err := dc.FromPayloads(a.Result, &result); err != nil {
					return h, err
				}
				if result.Accepted {
					h.Accepted++
				}
			case tc.NICoModule + "/dpu_reprovision":
				var result nico.DpuReprovisionResult
				if err := dc.FromPayloads(a.Result, &result); err != nil {
					return h, err
				}
				if result.Mode != "Set" || result.AcceptedAt.IsZero() {
					return h, fmt.Errorf("firmware lacks an accepted Set receipt")
				}
				h.Accepted++
				receipt = &result
			case tc.NICoModule + "/read_dpu_recovery":
				var args nico.DpuRecoveryArgs
				if err := dc.FromPayloads(original.Input, &args); err != nil {
					return h, err
				}
				if args.Policy == nil || args.Policy.ContractReference != tc.ContractReference || args.Action != tc.Action || args.HostMachineID != tc.HostID || args.SiteID != tc.SiteID || args.DataHall != tc.DataHall {
					return h, fmt.Errorf("recovery uses another contract, action or identity")
				}
				expected, actual := slices.Clone(tc.DpuIDs), slices.Clone(args.DpuMachineIDs)
				slices.Sort(expected)
				slices.Sort(actual)
				if !slices.Equal(expected, actual) {
					return h, fmt.Errorf("recovery DPU scope mismatch")
				}
				if args.Policy.HealthSource != tc.HealthSource || !slices.Equal(args.Policy.RequiredProbes, tc.RequiredProbes) || args.Policy.StableFor != stable || args.Policy.MaxHealthAge != age || !slices.Equal(args.Policy.HostReadyStates, tc.HostReadyStates) || !slices.Equal(args.Policy.DpuReadyStates, tc.ReadyStates) || !slices.Equal(args.Policy.DpuDownStates, tc.DownStates) {
					return h, fmt.Errorf("recovery uses unapproved health, timing or lifecycle policy")
				}
				if tc.Action == "firmware" {
					for component, version := range tc.ExpectedVersions {
						if args.ExpectedVersions[component] != version {
							return h, fmt.Errorf("recovery firmware baseline differs from approved version")
						}
					}
				}
				var sample nico.DpuRecoverySample
				if err := dc.FromPayloads(a.Result, &sample); err != nil {
					return h, err
				}
				h.Samples = append(h.Samples, sample)
				h.SampleTimes = append(h.SampleTimes, e.GetEventTime().AsTime())
			case "claim/complete_dpu_recovery":
				var result struct{ Completed bool }
				if err := dc.FromPayloads(a.Result, &result); err != nil {
					return h, err
				}
				if !result.Completed {
					return h, fmt.Errorf("claim completion activity returned false")
				}
				var args struct{ Evidence *dpurecovery.Result }
				if err := dc.FromPayloads(original.Input, &args); err != nil {
					return h, err
				}
				if err := args.Evidence.ValidateOwnerIdentity(id, runID); err != nil {
					return h, err
				}
				evidence := args.Evidence
				if evidence.HostMachineID != tc.HostID || evidence.SiteID != tc.SiteID || evidence.DataHall != tc.DataHall || evidence.Action != tc.Action {
					return h, fmt.Errorf("completed recovery has a different target")
				}
				if !evidence.VerifiedAt.Before(e.GetEventTime().AsTime().Add(time.Second)) {
					return h, fmt.Errorf("claim completed before evidence was verified")
				}
				if evidence.VerifiedAt.Sub(evidence.StartedAt) < stable {
					return h, fmt.Errorf("claim completed before the stable health duration")
				}
				h.Completions++
				h.Evidence = evidence
			}
		}
		if a := e.GetActivityTaskFailedEventAttributes(); a != nil && scheduled[a.GetScheduledEventId()].GetActivityType().GetName() == tc.NICoModule+"/read_dpu_recovery" {
			h.Samples = append(h.Samples, nico.DpuRecoverySample{})
			h.SampleTimes = append(h.SampleTimes, e.GetEventTime().AsTime())
		}
		if e.GetWorkflowExecutionCompletedEventAttributes() != nil {
			h.Closed = true
			h.Completed = true
		}
		if a := e.GetWorkflowExecutionFailedEventAttributes(); a != nil {
			h.Closed = true
			h.Failed = true
			for f := a.GetFailure(); f != nil; f = f.GetCause() {
				h.Failure += f.GetMessage() + "\n"
			}
		}
		if e.GetWorkflowExecutionCanceledEventAttributes() != nil || e.GetWorkflowExecutionTimedOutEventAttributes() != nil || e.GetWorkflowExecutionTerminatedEventAttributes() != nil || e.GetWorkflowExecutionContinuedAsNewEventAttributes() != nil {
			h.Closed = true
			h.Failed = true
			h.Failure = "unexpected cancellation, timeout, termination or replacement run"
		}
	}
	if h.Completions > 0 {
		if h.Accepted != 1 || h.Evidence == nil || len(h.Samples) < 2 {
			return h, fmt.Errorf("claim completed without accepted action and recovery observations")
		}
		if !stableHealth(tc, h) {
			return h, fmt.Errorf("recorded fresh healthy observations do not span the approved stable interval")
		}
		for _, id := range tc.DpuIDs {
			transition := false
			for _, sample := range h.Samples {
				for _, dpu := range sample.Dpus {
					if dpu.ID == id && !dpu.ObservedAt.Before(h.Evidence.StartedAt) && ((tc.Action == "restart" && slices.Contains(tc.DownStates, dpu.State)) || (tc.Action == "firmware" && dpu.Pending && dpu.PendingFirmware && receipt != nil && !dpu.PendingRequestedAt.Before(receipt.SubmittedAt) && !dpu.PendingRequestedAt.After(receipt.AcceptedAt))) {
						transition = true
					}
				}
			}
			if !transition {
				return h, fmt.Errorf("claim completed without observed %s progression for %s", tc.Action, id)
			}
			final := h.Samples[len(h.Samples)-1]
			found := false
			if !slices.Contains(tc.HostReadyStates, final.HostState) {
				return h, fmt.Errorf("final host state is not approved ready")
			}
			for _, dpu := range final.Dpus {
				if dpu.ID == id {
					found = true
					if !slices.Contains(tc.ReadyStates, dpu.State) || dpu.Pending {
						return h, fmt.Errorf("final DPU sample is not ready or still has pending work")
					}
					for component, version := range tc.ExpectedVersions {
						if dpu.Versions[component] != version {
							return h, fmt.Errorf("final inventory does not match approved baseline")
						}
					}
					if err := verifyHealth(tc, dpu, h.Evidence); err != nil {
						return h, err
					}
				}
			}
			if !found {
				return h, fmt.Errorf("final recovery sample omitted a target DPU")
			}
		}
	}
	h.Failure = strings.TrimSpace(h.Failure)
	return h, nil
}

func verifyHealth(tc Case, d nico.DpuRecoveryDpu, e *dpurecovery.Result) error {
	age, err := time.ParseDuration(tc.MaxHealthAge)
	if err != nil || age <= 0 {
		return fmt.Errorf("invalid health age %q", tc.MaxHealthAge)
	}
	fresh := func(at time.Time) bool {
		return !at.IsZero() && !at.Before(e.StartedAt) && !at.After(e.VerifiedAt) && e.VerifiedAt.Sub(at) <= age
	}
	if !fresh(d.ObservedAt) {
		return fmt.Errorf("final Core observation is not fresh")
	}
	required := 0
	for _, report := range d.HealthReports {
		if report == nil || len(report.Alerts) > 0 {
			return fmt.Errorf("final health report is missing or has alerts")
		}
		if report.Source != tc.HealthSource {
			continue
		}
		required++
		at, err := time.Parse(time.RFC3339Nano, report.ObservedAt)
		if err != nil || !fresh(at) {
			return fmt.Errorf("required health report is not fresh")
		}
		for _, probe := range tc.RequiredProbes {
			if !slices.ContainsFunc(report.Successes, func(p *nico.HealthProbe) bool { return p != nil && p.ID == probe }) {
				return fmt.Errorf("required health success probe is missing")
			}
		}
	}
	if required != 1 {
		return fmt.Errorf("required health source is missing or duplicated")
	}
	return nil
}

func stableHealth(tc Case, h History) bool {
	if h.Evidence == nil || len(h.SampleTimes) != len(h.Samples) {
		return false
	}
	stable, err := time.ParseDuration(tc.StableFor)
	if err != nil || stable <= 0 {
		return false
	}
	age, err := time.ParseDuration(tc.MaxHealthAge)
	if err != nil || age <= 0 {
		return false
	}
	var first, last, previousSample time.Time
	for i, sample := range h.Samples {
		healthy := slices.Contains(tc.HostReadyStates, sample.HostState) && len(sample.Dpus) == len(tc.DpuIDs)
		clock := h.SampleTimes[i]
		e := *h.Evidence
		e.VerifiedAt = clock
		if !previousSample.IsZero() && clock.Sub(previousSample) > age {
			first = time.Time{}
			last = time.Time{}
		}
		previousSample = clock
		for _, id := range tc.DpuIDs {
			index := slices.IndexFunc(sample.Dpus, func(d nico.DpuRecoveryDpu) bool { return d.ID == id })
			if index < 0 {
				healthy = false
				continue
			}
			d := sample.Dpus[index]
			if !slices.Contains(tc.ReadyStates, d.State) || d.Pending || verifyHealth(tc, d, &e) != nil {
				healthy = false
				continue
			}
			for component, version := range tc.ExpectedVersions {
				if d.Versions[component] != version {
					healthy = false
				}
			}
			if d.ObservedAt.Before(clock) {
				clock = d.ObservedAt
			}
			for _, report := range d.HealthReports {
				if report != nil && report.Source == tc.HealthSource {
					at, err := time.Parse(time.RFC3339Nano, report.ObservedAt)
					if err != nil {
						healthy = false
					} else if at.Before(clock) {
						clock = at
					}
				}
			}
		}
		if !healthy {
			first = time.Time{}
			last = time.Time{}
			continue
		}
		if first.IsZero() || clock.Before(last) {
			first = clock
		}
		last = clock
	}
	return !first.IsZero() && last.Sub(first) >= stable
}
