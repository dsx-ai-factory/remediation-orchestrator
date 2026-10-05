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
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

// taskRunBody decodes the request a create or transition call would send.
func taskRunBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	return body
}

func firmwareRun(version string, subTargets ...string) *TaskRunOperation {
	return &TaskRunOperation{Firmware: &FirmwareOperation{Version: version, SubTargets: subTargets}}
}

// --- reads ---

func TestListTaskRuns_RequestAndResponse(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test org/nico/task/run" {
			t.Errorf("path = %s", r.URL.Path)
		}
		query := r.URL.Query()
		if query.Get("status") != TaskRunStatusRunning || query.Get("operationType") != OperationTypeFirmwareControl {
			t.Errorf("query = %v", query)
		}
		fmt.Fprint(w, `[{"id":"run-1","name":"fw","status":"Running","totalPhases":3},
			{"id":"run-2","name":"fw2","status":"Paused","statusReason":"PhaseGate"}]`)
	})

	runs, err := c.ListTaskRuns(context.Background(), ListTaskRunsArgs{
		SiteID: "site-1", Status: TaskRunStatusRunning, OperationType: OperationTypeFirmwareControl,
	})
	if err != nil {
		t.Fatalf("ListTaskRuns: %v", err)
	}
	if len(runs) != 2 || runs[0].TotalPhases != 3 {
		t.Fatalf("runs = %#v", runs)
	}
	attrs := toAnyMap(runs[1].Attrs())
	if attrs["at_phase_gate"] == nil {
		t.Error("TaskRun.Attrs() missing at_phase_gate")
	}
}

// NICo's list filter enum omits Unknown, so filtering on it would be a 400.
func TestListTaskRuns_RejectsUnfilterableStatus(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})

	for _, status := range []string{TaskRunStatusUnknown, "Bogus"} {
		if _, err := c.ListTaskRuns(context.Background(), ListTaskRunsArgs{
			SiteID: "site-1", Status: status,
		}); err == nil {
			t.Errorf("status %q accepted, want rejection", status)
		}
	}
}

func TestGetTaskRun_IncludeStatsAndDecoding(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test org/nico/task/run/run-1" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.URL.Query().Get("includeStats") != "true" {
			t.Errorf("includeStats = %q", r.URL.Query().Get("includeStats"))
		}
		fmt.Fprint(w, `{"id":"run-1","status":"Running","stats":{
			"currentPhase":{"phaseIndex":1,"selectedTargets":10,
				"outcomeCounts":{"completed":7,"failed":1,"terminated":0,"skipped":2}},
			"cumulativePhase":{"phaseIndex":1,"selectedTargets":20}}}`)
	})

	run, err := c.GetTaskRun(context.Background(), "run-1", "site-1", true)
	if err != nil {
		t.Fatalf("GetTaskRun: %v", err)
	}
	if run.Stats == nil || run.Stats.CurrentPhase == nil {
		t.Fatalf("stats = %#v", run.Stats)
	}
	if run.Stats.CurrentPhase.OutcomeCounts.Completed != 7 || run.Stats.CurrentPhase.OutcomeCounts.Skipped != 2 {
		t.Errorf("outcome counts = %#v", run.Stats.CurrentPhase.OutcomeCounts)
	}
}

func TestGetTaskRun_RejectsMismatchedOrUnknownResponses(t *testing.T) {
	for name, payload := range map[string]string{
		"id mismatch":    `{"id":"other","status":"Running"}`,
		"unknown status": `{"id":"run-1","status":"Sideways"}`,
	} {
		t.Run(name, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, payload)
			})
			if _, err := c.GetTaskRun(context.Background(), "run-1", "site-1", false); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

// --- create ---

func TestCreateTaskRun_BuildsNestedRequestBody(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/v2/org/test org/nico/task/run" {
			t.Errorf("path = %s", r.URL.Path)
		}
		body := taskRunBody(t, r)
		if body["siteId"] != "site-1" || body["name"] != "campaign" {
			t.Errorf("body = %#v", body)
		}

		options := body["options"].(map[string]any)
		if options["maxConcurrentTargets"] != float64(4) {
			t.Errorf("maxConcurrentTargets = %v", options["maxConcurrentTargets"])
		}
		phase := options["phasePolicy"].(map[string]any)
		pct := phase["percentage"].(map[string]any)
		if !reflect.DeepEqual(pct["phases"], []any{float64(10), float64(40), float64(50)}) {
			t.Errorf("phases = %#v", pct["phases"])
		}
		if _, present := phase["equal"]; present {
			t.Error("only the chosen phase policy branch may be sent")
		}
		gates := options["safetyPolicy"].(map[string]any)["gates"].([]any)
		if len(gates) != 2 {
			t.Errorf("gates = %#v", gates)
		}
		retry := options["conflictPolicy"].(map[string]any)["retry"].(map[string]any)
		if retry["retryTimeout"] != "30m" {
			t.Errorf("retry = %#v", retry)
		}

		operation := body["operation"].(map[string]any)
		firmware := operation["firmware"].(map[string]any)
		if firmware["version"] != "milestone" {
			t.Errorf("firmware = %#v", firmware)
		}
		if _, present := firmware["overrideVersionCheck"]; present {
			t.Errorf("default overrideVersionCheck must be omitted: %#v", firmware)
		}
		selector := body["selector"].(map[string]any)["percentage"].(map[string]any)
		if selector["percent"] != float64(25) {
			t.Errorf("selector = %#v", selector)
		}

		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"run-1","name":"campaign","status":"Pending"}`)
	})

	run, err := c.CreateTaskRun(context.Background(), CreateTaskRunArgs{
		Name: "campaign", SiteID: "site-1", Operation: firmwareRun("milestone", "bmc"),
		MaxConcurrentTargets: 4,
		PhasePolicy:          &PhasePolicy{Percentage: &PhaseListPolicy{Phases: []int{10, 40, 50}}},
		SafetyGates: []*SafetyGate{
			{FailureRate: &FailureRateGate{ThresholdPercent: 20, Scope: GateScopeCurrentPhase}},
			{FailureCount: &FailureCountGate{ThresholdCount: 5, Scope: GateScopeCumulativeRun}},
		},
		RetryTimeout: "30m", SelectorPercent: 25,
	})
	if err != nil {
		t.Fatalf("CreateTaskRun: %v", err)
	}
	if run.ID != "run-1" || run.Status != TaskRunStatusPending {
		t.Errorf("run = %#v", run)
	}
}

// NICo nests excludeRunIds under operation, and building the request must not
// mutate the operation value the script still holds.
func TestCreateTaskRun_NestsExcludeRunIDsWithoutMutatingOperation(t *testing.T) {
	operation := firmwareRun("milestone")
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		body := taskRunBody(t, r)
		got := body["operation"].(map[string]any)["excludeRunIds"]
		if !reflect.DeepEqual(got, []any{"prior-1"}) {
			t.Errorf("excludeRunIds = %#v", got)
		}
		if _, present := body["excludeRunIds"]; present {
			t.Error("excludeRunIds belongs under operation, not at the top level")
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"run-1","status":"Pending"}`)
	})

	if _, err := c.CreateTaskRun(context.Background(), CreateTaskRunArgs{
		Name: "campaign", Operation: operation, MaxConcurrentTargets: 1,
		ExcludeRunIDs: []string{"prior-1"},
	}); err != nil {
		t.Fatalf("CreateTaskRun: %v", err)
	}
	if operation.ExcludeRunIDs != nil {
		t.Errorf("caller's operation was mutated: %#v", operation.ExcludeRunIDs)
	}
}

// A full-scope run must omit the selector rather than send percent 100, which
// NICo would treat as an explicit subset.
func TestCreateTaskRun_OmitsSelectorAndOptionalPoliciesWhenUnset(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		body := taskRunBody(t, r)
		if _, present := body["selector"]; present {
			t.Error("selector must be omitted for a full-scope run")
		}
		options := body["options"].(map[string]any)
		for _, key := range []string{"safetyPolicy", "conflictPolicy", "orderingPolicy", "phasePolicy"} {
			if _, present := options[key]; present {
				t.Errorf("option %q must be omitted when unset", key)
			}
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"run-1","status":"Pending"}`)
	})

	for _, percent := range []int{0, 100} {
		if _, err := c.CreateTaskRun(context.Background(), CreateTaskRunArgs{
			Name: "campaign", Operation: firmwareRun("milestone"),
			MaxConcurrentTargets: 1, SelectorPercent: percent,
		}); err != nil {
			t.Fatalf("CreateTaskRun(percent=%d): %v", percent, err)
		}
	}
}

func TestCreateTaskRun_RejectsInvalidRequests(t *testing.T) {
	base := func() CreateTaskRunArgs {
		return CreateTaskRunArgs{Name: "campaign", Operation: firmwareRun("milestone"), MaxConcurrentTargets: 1}
	}
	cases := map[string]func(*CreateTaskRunArgs){
		"missing name":         func(a *CreateTaskRunArgs) { a.Name = "" },
		"missing operation":    func(a *CreateTaskRunArgs) { a.Operation = nil },
		"missing version":      func(a *CreateTaskRunArgs) { a.Operation = firmwareRun("") },
		"unknown sub target":   func(a *CreateTaskRunArgs) { a.Operation = firmwareRun("m", "nonsense") },
		"zero concurrency":     func(a *CreateTaskRunArgs) { a.MaxConcurrentTargets = 0 },
		"negative concurrency": func(a *CreateTaskRunArgs) { a.MaxConcurrentTargets = -1 },
		"percentages below 100": func(a *CreateTaskRunArgs) {
			a.PhasePolicy = &PhasePolicy{Percentage: &PhaseListPolicy{Phases: []int{10, 20}}}
		},
		"two phase policies": func(a *CreateTaskRunArgs) {
			a.PhasePolicy = &PhasePolicy{Equal: &PhaseCountPolicy{PhaseCount: 2}, Count: &PhaseListPolicy{Phases: []int{1}}}
		},
		"empty gate": func(a *CreateTaskRunArgs) { a.SafetyGates = []*SafetyGate{{}} },
		"gate with both branches": func(a *CreateTaskRunArgs) {
			a.SafetyGates = []*SafetyGate{{FailureRate: &FailureRateGate{ThresholdPercent: 1}, FailureCount: &FailureCountGate{ThresholdCount: 1}}}
		},
		"unknown gate scope": func(a *CreateTaskRunArgs) {
			a.SafetyGates = []*SafetyGate{{FailureRate: &FailureRateGate{ThresholdPercent: 1, Scope: "later"}}}
		},
		"unparsable duration":   func(a *CreateTaskRunArgs) { a.RetryTimeout = "half an hour" },
		"negative duration":     func(a *CreateTaskRunArgs) { a.InitialRetryDelay = "-5s" },
		"selector out of range": func(a *CreateTaskRunArgs) { a.SelectorPercent = 101 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
				t.Error("request must not reach NICo")
			})
			args := base()
			mutate(&args)
			if _, err := c.CreateTaskRun(context.Background(), args); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

// --- lifecycle transitions ---

func TestTaskRunTransitions_PathsAndAcceptedStatus(t *testing.T) {
	for verb, call := range map[string]func(*client, TaskRunRefArgs) (*TaskRun, error){
		"pause":   func(c *client, a TaskRunRefArgs) (*TaskRun, error) { return c.PauseTaskRun(context.Background(), a) },
		"resume":  func(c *client, a TaskRunRefArgs) (*TaskRun, error) { return c.ResumeTaskRun(context.Background(), a) },
		"advance": func(c *client, a TaskRunRefArgs) (*TaskRun, error) { return c.AdvanceTaskRun(context.Background(), a) },
		"cancel":  func(c *client, a TaskRunRefArgs) (*TaskRun, error) { return c.CancelTaskRun(context.Background(), a) },
	} {
		t.Run(verb, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
				want := "/v2/org/test org/nico/task/run/run-1/" + verb
				if r.URL.Path != want {
					t.Errorf("path = %s, want %s", r.URL.Path, want)
				}
				if body := taskRunBody(t, r); body["siteId"] != "site-1" {
					t.Errorf("siteId = %v", body["siteId"])
				}
				w.WriteHeader(http.StatusAccepted)
				fmt.Fprint(w, `{"id":"run-1","status":"Paused","statusReason":"OperatorPaused"}`)
			})

			run, err := call(c, TaskRunRefArgs{RunID: "run-1", SiteID: "site-1"})
			if err != nil {
				t.Fatalf("%s: %v", verb, err)
			}
			if run.ID != "run-1" {
				t.Errorf("run = %#v", run)
			}
		})
	}
}

// Only cancel records a reason, so the other transitions must not send one.
func TestCancelTaskRun_SendsReasonAndOthersDoNot(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		body := taskRunBody(t, r)
		if r.URL.Path == "/v2/org/test org/nico/task/run/run-1/cancel" {
			if body["reason"] != "superseded" {
				t.Errorf("reason = %v", body["reason"])
			}
		} else if _, present := body["reason"]; present {
			t.Errorf("%s must not send a reason", r.URL.Path)
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"run-1","status":"Cancelled"}`)
	})

	if _, err := c.CancelTaskRun(context.Background(), TaskRunRefArgs{RunID: "run-1", Reason: "superseded"}); err != nil {
		t.Fatalf("CancelTaskRun: %v", err)
	}
	if _, err := c.PauseTaskRun(context.Background(), TaskRunRefArgs{RunID: "run-1"}); err != nil {
		t.Fatalf("PauseTaskRun: %v", err)
	}
}

func TestTaskRunTransitions_RejectMissingRunID(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})

	if _, err := c.PauseTaskRun(context.Background(), TaskRunRefArgs{}); err == nil {
		t.Fatal("expected rejection of an empty run id")
	}
}

// --- activities ---

func TestTaskRunActivitiesReturnNativeValues(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusAccepted)
			fmt.Fprint(w, `{"id":"run-1","status":"Paused"}`)
			return
		}
		fmt.Fprint(w, `[{"id":"run-1","status":"Running"}]`)
	})
	acts := rackActivities(t, c)

	list, err := executeTestActivity(t, acts.ListTaskRunsActivity, ListTaskRunsArgs{DataHall: "dh1", SiteID: "site-1"})
	if err != nil {
		t.Fatalf("ListTaskRunsActivity: %v", err)
	}
	if len(list.TaskRuns) != 1 || list.TaskRuns[0].ID != "run-1" {
		t.Errorf("list = %#v", list)
	}

	run, err := executeTestActivity(t, acts.PauseTaskRunActivity, TaskRunRefArgs{DataHall: "dh1", RunID: "run-1", SiteID: "site-1"})
	if err != nil {
		t.Fatalf("PauseTaskRunActivity: %v", err)
	}
	if run.TaskRun.ID != "run-1" {
		t.Errorf("run = %#v", run)
	}
}

func TestTaskRunActivities_RejectEmptySiteID(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})
	acts := rackActivities(t, c)

	_, err := executeTestActivity(t, acts.CreateTaskRunActivity, CreateTaskRunArgs{
		DataHall: "dh1",
		Name:     "campaign", Operation: firmwareRun("milestone"), MaxConcurrentTargets: 1,
	})
	if err == nil {
		t.Fatal("expected rejection of an empty site id")
	}
	assertApplicationError(t, err, nicoAPIErrorType, true)
}

func TestCancelTaskRunBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body := taskRunBody(t, r)
		if r.URL.Path != "/v2/org/test org/nico/task/run/run-2/cancel" || body["siteId"] != "site-2" || body["reason"] != "superseded" {
			t.Errorf("request path=%s body=%#v", r.URL.Path, body)
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"run-2","status":"Cancelled"}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, cancelTaskRunActFn: temporalutil.NewExecuteActivityFunc[TaskRunRefArgs, CancelTaskRunResult]("nico", "cancel_task_run", nil, temporalutil.DefaultFastTimeout)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.CancelTaskRunActivity, activity.RegisterOptions{Name: "nico/cancel_task_run"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.cancel_task_run(\"hall-2\", \"run-2\", \"site-2\", reason=\"superseded\")\n")
	if err != nil {
		t.Fatalf("cancel_task_run binding: %v", err)
	}
	if run, ok := result.(*TaskRun); !ok || run.ID != "run-2" || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestCancelTaskRunBindingRejectsInvalidIdentityWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"missing run id": "def main():\n    return nico.cancel_task_run(\"hall-1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{activities: a, cancelTaskRunActFn: temporalutil.NewExecuteActivityFunc[TaskRunRefArgs, CancelTaskRunResult]("nico", "cancel_task_run", nil, temporalutil.DefaultFastTimeout)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.CancelTaskRunActivity, activity.RegisterOptions{Name: "nico/cancel_task_run"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("cancel_task_run succeeded, want identity error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

func TestAdvanceTaskRunBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body := taskRunBody(t, r)
		if r.URL.Path != "/v2/org/test org/nico/task/run/run-2/advance" || body["siteId"] != "site-2" || body["expectedPhaseIndex"] != float64(3) {
			t.Errorf("request path=%s body=%#v", r.URL.Path, body)
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"run-2","status":"Running"}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, advanceTaskRunActFn: temporalutil.NewExecuteActivityFunc[TaskRunRefArgs, AdvanceTaskRunResult]("nico", "advance_task_run", nil, temporalutil.DefaultFastTimeout)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.AdvanceTaskRunActivity, activity.RegisterOptions{Name: "nico/advance_task_run"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.advance_task_run(\"hall-2\", \"run-2\", \"site-2\", expected_phase_index=3)\n")
	if err != nil {
		t.Fatalf("advance_task_run binding: %v", err)
	}
	if run, ok := result.(*TaskRun); !ok || run.ID != "run-2" || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestAdvanceTaskRunBindingRejectsInvalidIdentityWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"missing run id": "def main():\n    return nico.advance_task_run(\"hall-1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{activities: a, advanceTaskRunActFn: temporalutil.NewExecuteActivityFunc[TaskRunRefArgs, AdvanceTaskRunResult]("nico", "advance_task_run", nil, temporalutil.DefaultFastTimeout)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.AdvanceTaskRunActivity, activity.RegisterOptions{Name: "nico/advance_task_run"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("advance_task_run succeeded, want identity error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

func TestResumeTaskRunBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if body := taskRunBody(t, r); r.URL.Path != "/v2/org/test org/nico/task/run/run-2/resume" || body["siteId"] != "site-2" {
			t.Errorf("request path=%s body=%#v", r.URL.Path, body)
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"run-2","status":"Running"}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, resumeTaskRunActFn: temporalutil.NewExecuteActivityFunc[TaskRunRefArgs, ResumeTaskRunResult]("nico", "resume_task_run", nil, temporalutil.DefaultFastTimeout)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.ResumeTaskRunActivity, activity.RegisterOptions{Name: "nico/resume_task_run"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.resume_task_run(\"hall-2\", \"run-2\", \"site-2\")\n")
	if err != nil {
		t.Fatalf("resume_task_run binding: %v", err)
	}
	if run, ok := result.(*TaskRun); !ok || run.ID != "run-2" || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestResumeTaskRunBindingRejectsInvalidIdentityWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"missing run id": "def main():\n    return nico.resume_task_run(\"hall-1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{activities: a, resumeTaskRunActFn: temporalutil.NewExecuteActivityFunc[TaskRunRefArgs, ResumeTaskRunResult]("nico", "resume_task_run", nil, temporalutil.DefaultFastTimeout)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.ResumeTaskRunActivity, activity.RegisterOptions{Name: "nico/resume_task_run"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("resume_task_run succeeded, want identity error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

func TestPauseTaskRunBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body := taskRunBody(t, r)
		if r.Method != http.MethodPost || r.URL.Path != "/v2/org/test org/nico/task/run/run-2/pause" || body["siteId"] != "site-2" {
			t.Errorf("request path=%s body=%#v", r.URL.Path, body)
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"run-2","status":"Paused"}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, pauseTaskRunActFn: temporalutil.NewExecuteActivityFunc[TaskRunRefArgs, PauseTaskRunResult](
		"nico", "pause_task_run", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.PauseTaskRunActivity, activity.RegisterOptions{Name: "nico/pause_task_run"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.pause_task_run(\"hall-2\", \"run-2\", \"site-2\")\n")
	if err != nil {
		t.Fatalf("pause_task_run binding: %v", err)
	}
	if run, ok := result.(*TaskRun); !ok || run.ID != "run-2" || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestPauseTaskRunBindingRejectsInvalidIdentityWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"missing run id": "def main():\n    return nico.pause_task_run(\"hall-1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{activities: a, pauseTaskRunActFn: temporalutil.NewExecuteActivityFunc[TaskRunRefArgs, PauseTaskRunResult](
				"nico", "pause_task_run", nil, temporalutil.DefaultFastTimeout,
			)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.PauseTaskRunActivity, activity.RegisterOptions{Name: "nico/pause_task_run"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("pause_task_run succeeded, want identity error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

func TestGetTaskRunBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v2/org/test org/nico/task/run/run-2" || r.URL.Query().Get("siteId") != "site-2" || r.URL.Query().Get("includeStats") != "true" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		fmt.Fprint(w, `{"id":"run-2","status":"Running","stats":{"currentPhase":{"phaseIndex":1}}}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, getTaskRunActFn: temporalutil.NewExecuteActivityFunc[GetTaskRunArgs, GetTaskRunResult](
		"nico", "get_task_run", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.GetTaskRunActivity, activity.RegisterOptions{Name: "nico/get_task_run"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.get_task_run(\"hall-2\", \"run-2\", \"site-2\", include_stats=True)\n")
	if err != nil {
		t.Fatalf("get_task_run binding: %v", err)
	}
	if run, ok := result.(*TaskRun); !ok || run.ID != "run-2" || run.Stats == nil || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestGetTaskRunBindingRejectsInvalidIdentityWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"missing run id": "def main():\n    return nico.get_task_run(\"hall-1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{activities: a, getTaskRunActFn: temporalutil.NewExecuteActivityFunc[GetTaskRunArgs, GetTaskRunResult](
				"nico", "get_task_run", nil, temporalutil.DefaultFastTimeout,
			)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.GetTaskRunActivity, activity.RegisterOptions{Name: "nico/get_task_run"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("get_task_run succeeded, want identity error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

func TestListTaskRunsBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v2/org/test org/nico/task/run" || query.Get("siteId") != "site-2" || query.Get("status") != TaskRunStatusRunning || query.Get("operationType") != OperationTypeFirmwareControl || query.Get("pageNumber") != "2" || query.Get("pageSize") != "5" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		fmt.Fprint(w, `[{"id":"run-2","status":"Running"}]`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, listTaskRunsActFn: temporalutil.NewExecuteActivityFunc[ListTaskRunsArgs, ListTaskRunsResult](
		"nico", "list_task_runs", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.ListTaskRunsActivity, activity.RegisterOptions{Name: "nico/list_task_runs"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.list_task_runs(\"hall-2\", \"site-2\", status=nico.TASK_RUN_STATUS_RUNNING, operation_type=nico.OPERATION_TYPE_FIRMWARE_CONTROL, page_number=2, page_size=5)\n")
	if err != nil {
		t.Fatalf("list_task_runs binding: %v", err)
	}
	if got, ok := result.([]any); !ok || len(got) != 1 || got[0].(*TaskRun).ID != "run-2" || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestListTaskRunsBindingConvertsNICoNullToEmptyList(t *testing.T) {
	client := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "null") })
	a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
	m := &Module{activities: a, listTaskRunsActFn: temporalutil.NewExecuteActivityFunc[ListTaskRunsArgs, ListTaskRunsResult](
		"nico", "list_task_runs", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.ListTaskRunsActivity, activity.RegisterOptions{Name: "nico/list_task_runs"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.list_task_runs(\"hall-1\", \"site-1\")\n")
	if err != nil {
		t.Fatalf("list_task_runs binding: %v", err)
	}
	if got, ok := result.([]any); !ok || len(got) != 0 {
		t.Fatalf("result=%#v, want non-nil empty list", result)
	}
}

func TestCreateTaskRunBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body := taskRunBody(t, r)
		if r.Method != http.MethodPost || r.URL.Path != "/v2/org/test org/nico/task/run" || body["siteId"] != "site-2" || body["name"] != "campaign" || body["description"] != "fixture campaign" {
			t.Errorf("request path=%s body=%#v", r.URL.Path, body)
		}
		operation := body["operation"].(map[string]any)
		firmware := operation["firmware"].(map[string]any)
		if firmware["version"] != "bundle" || firmware["overrideVersionCheck"] != true || !reflect.DeepEqual(firmware["subTargets"], []any{"bmc"}) || !reflect.DeepEqual(operation["excludeRunIds"], []any{"prior-1"}) {
			t.Errorf("operation = %#v", operation)
		}
		if _, present := body["overrideVersionCheck"]; present {
			t.Errorf("overrideVersionCheck must be nested under operation.firmware: %#v", body)
		}
		if _, present := operation["overrideVersionCheck"]; present {
			t.Errorf("overrideVersionCheck must be nested under operation.firmware: %#v", operation)
		}
		options := body["options"].(map[string]any)
		if options["maxConcurrentTargets"] != float64(4) || options["phasePolicy"] == nil || options["safetyPolicy"] == nil || options["conflictPolicy"] == nil || options["orderingPolicy"] == nil || body["selector"] == nil {
			t.Errorf("options = %#v body=%#v", options, body)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"run-2","status":"Pending"}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, createTaskRunActFn: temporalutil.NewExecuteActivityFunc[CreateTaskRunArgs, CreateTaskRunResult](
		"nico", "create_task_run", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.CreateTaskRunActivity, activity.RegisterOptions{Name: "nico/create_task_run"})
	result, err := executeRackBinding(t, env, m, `def main():
    operation = nico.firmware_operation("bundle", sub_targets=["bmc"], rule_id="rule-2", override_version_check=True, override_readiness_check=True)
    policy = nico.phase_policy_equal(2, auto_advance=True)
    gate = nico.failure_count_gate(1, scope=nico.GATE_SCOPE_CUMULATIVE_RUN)
    return nico.create_task_run("hall-2", "campaign", "site-2", operation, 4, description="fixture campaign", phase_policy=policy, safety_gates=[gate], retry_timeout="30m", initial_retry_delay="10s", max_retry_delay="5m", ordering_seed="order", selector_percent=25, selector_seed="select", exclude_run_ids=["prior-1"])
`)
	if err != nil {
		t.Fatalf("create_task_run binding: %v", err)
	}
	if run, ok := result.(*TaskRun); !ok || run.ID != "run-2" || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestCreateTaskRunBindingUsesAgentRelay(t *testing.T) {
	var calls atomic.Int32
	client := agentRackAPIClient(t, "site-agent", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body := taskRunBody(t, r)
		if r.Method != http.MethodPost || r.URL.Path != "/v2/org/test org/nico/task/run" || body["siteId"] != "site-agent" {
			t.Errorf("Agent create request = %s %s body=%#v", r.Method, r.URL.Path, body)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":"run-agent","status":"Pending"}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-agent", siteID: "site-agent", client: client}}}
	m := &Module{activities: a, createTaskRunActFn: temporalutil.NewExecuteActivityFunc[CreateTaskRunArgs, CreateTaskRunResult](
		"nico", "create_task_run", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.CreateTaskRunActivity, activity.RegisterOptions{Name: "nico/create_task_run"})
	result, err := executeRackBinding(t, env, m, `def main():
    return nico.create_task_run("hall-agent", "campaign", "site-agent", nico.firmware_operation("milestone"), 1)
`)
	if err != nil {
		t.Fatalf("create_task_run Agent binding: %v", err)
	}
	if run, ok := result.(*TaskRun); !ok || run.ID != "run-agent" || calls.Load() != 1 {
		t.Fatalf("create Agent result=%#v calls=%d", result, calls.Load())
	}
}

func TestPauseTaskRunBindingUsesAgentRelay(t *testing.T) {
	var calls atomic.Int32
	client := agentRackAPIClient(t, "site-agent", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body := taskRunBody(t, r)
		if r.Method != http.MethodPost || r.URL.Path != "/v2/org/test org/nico/task/run/run-agent/pause" || body["siteId"] != "site-agent" {
			t.Errorf("Agent pause request = %s %s body=%#v", r.Method, r.URL.Path, body)
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"run-agent","status":"Paused"}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-agent", siteID: "site-agent", client: client}}}
	m := &Module{activities: a, pauseTaskRunActFn: temporalutil.NewExecuteActivityFunc[TaskRunRefArgs, PauseTaskRunResult](
		"nico", "pause_task_run", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.PauseTaskRunActivity, activity.RegisterOptions{Name: "nico/pause_task_run"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.pause_task_run(\"hall-agent\", \"run-agent\", \"site-agent\")\n")
	if err != nil {
		t.Fatalf("pause_task_run Agent binding: %v", err)
	}
	if run, ok := result.(*TaskRun); !ok || run.Status != TaskRunStatusPaused || calls.Load() != 1 {
		t.Fatalf("pause Agent result=%#v calls=%d", result, calls.Load())
	}
}

func TestAgentTaskRunMutationPreservesResponseClassification(t *testing.T) {
	for name, tc := range map[string]struct {
		status       int
		body         string
		nonRetryable bool
		wantType     string
	}{
		"definitive 400": {status: http.StatusBadRequest, body: `{"message":"bad campaign"}`, nonRetryable: true, wantType: nicoAPIErrorType},
		"overload 429":   {status: http.StatusTooManyRequests, body: `{"message":"slow down"}`},
		// The relay could not carry NICo's answer, so this witnesses the
		// unconfirmed transport path rather than NICo's response decoder.
		"relay could not carry NICo's answer": {status: http.StatusCreated, body: `{`, nonRetryable: true, wantType: nicoSubmissionUnconfirmedErrorType},
		"undecodable run":                     {status: http.StatusCreated, body: `[]`, nonRetryable: true, wantType: nicoSubmissionUnconfirmedErrorType},
		"missing response id":                 {status: http.StatusCreated, body: `{}`, nonRetryable: true, wantType: nicoSubmissionUnconfirmedErrorType},
	} {
		t.Run(name, func(t *testing.T) {
			client := agentRackAPIClient(t, "site-agent", func(w http.ResponseWriter, r *http.Request) {
				// The relay forwards the path verbatim, so a mutation that skips
				// scoping reaches NICo outside the org and hits nothing.
				if r.URL.Path != "/v2/org/test org/nico/task/run" {
					t.Errorf("relayed path = %q, want the org-scoped task run path", r.URL.Path)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			args := CreateTaskRunArgs{
				DataHall: "hall-agent",
				Name:     "campaign", SiteID: "site-agent", Operation: firmwareRun("milestone"), MaxConcurrentTargets: 1,
			}
			activities := &activities{halls: []dataHallEntry{{cluster: "hall-agent", siteID: "site-agent", client: client}}}
			_, err := executeTestActivity(t, activities.CreateTaskRunActivity, args)
			if tc.nonRetryable {
				assertApplicationError(t, err, tc.wantType, true)
				return
			}
			if err == nil {
				t.Fatal("Agent mutation succeeded, want error")
			}
			var appErr *temporal.ApplicationError
			if errors.As(err, &appErr) && appErr.NonRetryable() {
				t.Fatalf("Agent overload/relay error became non-retryable: %v", err)
			}
		})
	}
}

func TestWaitForTaskRunBindingPollsRunningToPausedAndTerminal(t *testing.T) {
	for _, finalStatus := range []string{TaskRunStatusPaused, TaskRunStatusCompletedWithFailures} {
		t.Run(finalStatus, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v2/org/test org/nico/task/run/run-2" || r.URL.Query().Get("siteId") != "site-2" {
					t.Errorf("request = %s %s", r.Method, r.URL.String())
				}
				if r.URL.Query().Has("includeStats") {
					t.Errorf("poll requested stats: %s", r.URL.String())
				}
				status := TaskRunStatusRunning
				if calls.Add(1) > 1 {
					status = finalStatus
				}
				fmt.Fprintf(w, `{"id":"run-2","status":%q,"statusMessage":"native detail"}`, status)
			})
			a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
			m := &Module{activities: a, waitForTaskRunActFn: temporalutil.NewExecuteActivityFunc[WaitForTaskRunArgs, WaitForTaskRunResult](
				"nico", "wait_for_task_run", nil, temporalutil.DefaultFastTimeout,
			)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.WaitForTaskRunActivity, activity.RegisterOptions{Name: "nico/wait_for_task_run"})
			result, err := executeRackBinding(t, env, m, "def main():\n    return nico.wait_for_task_run(\"hall-2\", \"run-2\", \"site-2\", timeout=\"1m\", poll_interval=\"1ms\")\n")
			if err != nil {
				t.Fatalf("wait_for_task_run binding: %v", err)
			}
			run, ok := result.(*TaskRun)
			if !ok || run.ID != "run-2" || run.Status != finalStatus || run.StatusMessage != "native detail" || calls.Load() != 2 {
				t.Fatalf("result=%#v calls=%d", result, calls.Load())
			}
		})
	}
}

func TestWaitForTaskRunBindingRejectsInvalidIdentityWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"missing run id": "def main():\n    return nico.wait_for_task_run(\"hall-1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{activities: a, waitForTaskRunActFn: temporalutil.NewExecuteActivityFunc[WaitForTaskRunArgs, WaitForTaskRunResult](
				"nico", "wait_for_task_run", nil, temporalutil.DefaultFastTimeout,
			)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.WaitForTaskRunActivity, activity.RegisterOptions{Name: "nico/wait_for_task_run"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("wait_for_task_run succeeded, want identity error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

func TestWaitForTaskRunBindingRejectsInvalidDurationsWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"unparseable timeout":   "def main():\n    return nico.wait_for_task_run(\"dh1\", \"run-1\", \"site-1\", timeout=\"later\")\n",
		"zero timeout":          "def main():\n    return nico.wait_for_task_run(\"dh1\", \"run-1\", \"site-1\", timeout=\"0s\")\n",
		"negative timeout":      "def main():\n    return nico.wait_for_task_run(\"dh1\", \"run-1\", \"site-1\", timeout=\"-1s\")\n",
		"unparseable interval":  "def main():\n    return nico.wait_for_task_run(\"dh1\", \"run-1\", \"site-1\", poll_interval=\"later\")\n",
		"zero interval":         "def main():\n    return nico.wait_for_task_run(\"dh1\", \"run-1\", \"site-1\", poll_interval=\"0s\")\n",
		"negative interval":     "def main():\n    return nico.wait_for_task_run(\"dh1\", \"run-1\", \"site-1\", poll_interval=\"-1s\")\n",
		"interval over timeout": "def main():\n    return nico.wait_for_task_run(\"dh1\", \"run-1\", \"site-1\", timeout=\"1s\", poll_interval=\"2s\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := rackActivities(t, client)
			m := &Module{activities: a, waitForTaskRunActFn: temporalutil.NewExecuteActivityFunc[WaitForTaskRunArgs, WaitForTaskRunResult](
				"nico", "wait_for_task_run", nil, temporalutil.DefaultFastTimeout,
			)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.WaitForTaskRunActivity, activity.RegisterOptions{Name: "nico/wait_for_task_run"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("wait_for_task_run succeeded, want duration error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

// A paused run is returned rather than polled, because only an operator or an
// advance clears a pause and waiting would block until timeout.
func TestWaitForTaskRunActivity_ReturnsTerminalAndPausedStatuses(t *testing.T) {
	for _, status := range []string{
		TaskRunStatusCompleted, TaskRunStatusCancelled, TaskRunStatusFailed,
		TaskRunStatusCompletedWithFailures, TaskRunStatusPaused,
	} {
		t.Run(status, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"id":"run-1","status":%q}`, status)
			})
			acts := rackActivities(t, c)

			run, err := executeTestActivity(t, acts.WaitForTaskRunActivity, WaitForTaskRunArgs{
				DataHall: "dh1",
				RunID:    "run-1", SiteID: "site-1",
			})
			if err != nil {
				t.Fatalf("WaitForTaskRunActivity: %v", err)
			}
			if run.TaskRun.Status != status {
				t.Errorf("status = %q, want %q", run.TaskRun.Status, status)
			}
		})
	}
}

func TestWaitForTaskRunActivity_RetriesWhileRunning(t *testing.T) {
	for _, status := range []string{TaskRunStatusPending, TaskRunStatusRunning} {
		t.Run(status, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"id":"run-1","status":%q}`, status)
			})
			acts := rackActivities(t, c)

			_, err := executeTestActivity(t, acts.WaitForTaskRunActivity, WaitForTaskRunArgs{
				DataHall: "dh1",
				RunID:    "run-1", SiteID: "site-1",
			})
			if err == nil {
				t.Fatal("expected a retryable pending error")
			}
			assertApplicationError(t, err, nicoTaskPendingErrorType, false)
		})
	}
}

func TestTaskRunAndTargetAttrsContainNoRouting(t *testing.T) {
	values := []struct {
		name  string
		attrs map[string]any
	}{
		{name: "TaskRun", attrs: toAnyMap((&TaskRun{}).Attrs())},
		{name: "TaskRunTarget", attrs: toAnyMap((&TaskRunTarget{}).Attrs())},
	}
	for _, value := range values {
		t.Run(value.name, func(t *testing.T) {
			for _, key := range []string{"data_hall", "cluster", "site_id"} {
				if _, present := value.attrs[key]; present {
					t.Fatalf("%s Attrs contains routing key %q", value.name, key)
				}
			}
		})
	}
}

// --- constructors and star surface ---

func TestTaskRunStatusClassification(t *testing.T) {
	for status, wantTerminal := range map[string]bool{
		TaskRunStatusUnknown:               false,
		TaskRunStatusPending:               false,
		TaskRunStatusRunning:               false,
		TaskRunStatusPaused:                false,
		TaskRunStatusCompleted:             true,
		TaskRunStatusCancelled:             true,
		TaskRunStatusFailed:                true,
		TaskRunStatusCompletedWithFailures: true,
	} {
		if got := isTerminalTaskRunStatus(status); got != wantTerminal {
			t.Errorf("isTerminalTaskRunStatus(%q) = %v, want %v", status, got, wantTerminal)
		}
		if !isKnownTaskRunStatus(status) {
			t.Errorf("isKnownTaskRunStatus(%q) = false", status)
		}
	}
	if isKnownTaskRunStatus("Sideways") {
		t.Error("an unrecognised status must not be treated as known")
	}
}

func TestValidatePhasePolicy(t *testing.T) {
	for name, tc := range map[string]struct {
		policy  *PhasePolicy
		wantErr bool
	}{
		"nil is a single phase": {nil, false},
		"equal":                 {&PhasePolicy{Equal: &PhaseCountPolicy{PhaseCount: 3}}, false},
		"equal zero":            {&PhasePolicy{Equal: &PhaseCountPolicy{PhaseCount: 0}}, true},
		"percentages total 100": {&PhasePolicy{Percentage: &PhaseListPolicy{Phases: []int{25, 25, 50}}}, false},
		"percentages total 90":  {&PhasePolicy{Percentage: &PhaseListPolicy{Phases: []int{40, 50}}}, true},
		"percentage zero phase": {&PhasePolicy{Percentage: &PhaseListPolicy{Phases: []int{0, 100}}}, true},
		"counts":                {&PhasePolicy{Count: &PhaseListPolicy{Phases: []int{1, 5}}}, false},
		"count negative":        {&PhasePolicy{Count: &PhaseListPolicy{Phases: []int{-1}}}, true},
		"two branches":          {&PhasePolicy{Equal: &PhaseCountPolicy{PhaseCount: 1}, Count: &PhaseListPolicy{Phases: []int{1}}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validatePhasePolicy(tc.policy); (err != nil) != tc.wantErr {
				t.Fatalf("validatePhasePolicy() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestTaskRunStarTypesCoverEveryReachableType(t *testing.T) {
	registered := map[reflect.Type]bool{}
	for _, starType := range taskRunStarTypes() {
		rt := starType.ReflectType()
		if registered[rt] {
			t.Errorf("type %s registered more than once", rt)
		}
		registered[rt] = true
	}
	for _, reachable := range []any{
		TaskRun{},
		TaskRunStats{},
		PhaseScopeStats{},
		OutcomeCounts{},
		TaskRunOperation{},
		FirmwareOperation{},
		PhasePolicy{},
		SafetyGate{},
		TaskRunTarget{},
	} {
		if rt := reflect.TypeOf(reachable); !registered[rt] {
			t.Errorf("type %s is returned by a task run binding but has no registered StarType", rt)
		}
	}
}

func TestTaskRunAttrs_Keys(t *testing.T) {
	required := map[string][]string{
		"TaskRun":           {"id", "status", "status_reason", "terminal", "paused", "at_phase_gate"},
		"FirmwareOperation": {"version", "rule_id", "override_version_check", "override_readiness_check", "sub_targets"},
		"PhasePolicy":       {"mode", "phases", "auto_advance"},
		"SafetyGate":        {"kind", "threshold", "scope"},
	}
	actual := map[string]map[string]interface{}{
		"TaskRun":           toAnyMap((&TaskRun{}).Attrs()),
		"FirmwareOperation": toAnyMap((&FirmwareOperation{}).Attrs()),
		"PhasePolicy":       toAnyMap((&PhasePolicy{}).Attrs()),
		"SafetyGate":        toAnyMap((&SafetyGate{}).Attrs()),
	}
	for typeName, keys := range required {
		if len(actual[typeName]) == 0 {
			t.Errorf("%s.Attrs() is empty", typeName)
		}
		for _, key := range keys {
			if _, ok := actual[typeName][key]; !ok {
				t.Errorf("%s.Attrs() missing key %q", typeName, key)
			}
		}
	}
}

// --- advance phase guard ---

// Phase indices are zero-based, so the guard has to survive as an explicit 0
// rather than being dropped by omitempty.
func TestAdvanceTaskRun_SendsExpectedPhaseIndexIncludingZero(t *testing.T) {
	for _, want := range []int{0, 3} {
		t.Run(fmt.Sprint(want), func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
				body := taskRunBody(t, r)
				got, present := body["expectedPhaseIndex"]
				if !present {
					t.Fatalf("expectedPhaseIndex missing from %#v", body)
				}
				if got != float64(want) {
					t.Errorf("expectedPhaseIndex = %v, want %d", got, want)
				}
				w.WriteHeader(http.StatusAccepted)
				fmt.Fprint(w, `{"id":"run-1","status":"Running"}`)
			})

			guard := want
			if _, err := c.AdvanceTaskRun(context.Background(), TaskRunRefArgs{
				RunID: "run-1", ExpectedPhaseIndex: &guard,
			}); err != nil {
				t.Fatalf("AdvanceTaskRun: %v", err)
			}
		})
	}
}

func TestAdvanceTaskRun_OmitsGuardWhenUnset(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if _, present := taskRunBody(t, r)["expectedPhaseIndex"]; present {
			t.Error("an unset guard must be omitted so NICo advances whichever phase is next")
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"run-1","status":"Running"}`)
	})

	if _, err := c.AdvanceTaskRun(context.Background(), TaskRunRefArgs{RunID: "run-1"}); err != nil {
		t.Fatalf("AdvanceTaskRun: %v", err)
	}
}

func TestAdvanceTaskRun_RejectsNegativeGuard(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})

	guard := -2
	if _, err := c.AdvanceTaskRun(context.Background(), TaskRunRefArgs{
		RunID: "run-1", ExpectedPhaseIndex: &guard,
	}); err == nil {
		t.Fatal("expected rejection of a negative phase index")
	}
}

// The other transitions never carry a phase guard.
func TestTaskRunTransitions_OmitPhaseGuard(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if _, present := taskRunBody(t, r)["expectedPhaseIndex"]; present {
			t.Errorf("%s must not send expectedPhaseIndex", r.URL.Path)
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"id":"run-1","status":"Paused"}`)
	})

	args := TaskRunRefArgs{RunID: "run-1"}
	for _, call := range []func() (*TaskRun, error){
		func() (*TaskRun, error) { return c.PauseTaskRun(context.Background(), args) },
		func() (*TaskRun, error) { return c.ResumeTaskRun(context.Background(), args) },
		func() (*TaskRun, error) { return c.CancelTaskRun(context.Background(), args) },
	} {
		if _, err := call(); err != nil {
			t.Fatalf("transition: %v", err)
		}
	}
}

// --- operation shape ---

// The check is on the one-of shape, not on the branch being firmware, so adding
// a second operation later is additive.
func TestValidateTaskRunOperation(t *testing.T) {
	for name, tc := range map[string]struct {
		operation *TaskRunOperation
		wantErr   bool
	}{
		"nil":                 {nil, true},
		"no branch set":       {&TaskRunOperation{}, true},
		"firmware":            {firmwareRun("milestone"), false},
		"firmware no version": {firmwareRun(""), true},
		"firmware bad target": {firmwareRun("milestone", "nonsense"), true},
		"firmware ok target":  {firmwareRun("milestone", "bmc", "bios"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateTaskRunOperation(tc.operation); (err != nil) != tc.wantErr {
				t.Fatalf("validateTaskRunOperation() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// --- task run targets ---

const twoTargets = `[
	{"id":"t1","runId":"run-1","rackId":"rack-1","sequenceIndex":0,"phaseIndex":0,
	 "status":"Completed","taskId":"task-1","created":"2026-08-25T10:00:00Z"},
	{"id":"t2","runId":"run-1","rackId":"rack-2","sequenceIndex":1,"phaseIndex":0,
	 "status":"Failed","taskId":"task-2","message":"bmc update failed"}
]`

func TestListTaskRunTargetsBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != "/v2/org/test org/nico/task/run/run-2/target" || query.Get("siteId") != "site-2" || query.Get("status") != TargetStatusFailed || query.Get("phaseScope") != PhaseScopeCurrentAndCompletedPhases || query.Get("pageNumber") != "2" || query.Get("pageSize") != "5" {
			t.Errorf("request = %s %s", r.Method, r.URL.String())
		}
		fmt.Fprint(w, `[{"id":"target-2","runId":"run-2","status":"Failed"}]`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, listTaskRunTargetsActFn: temporalutil.NewExecuteActivityFunc[ListTaskRunTargetsArgs, ListTaskRunTargetsResult](
		"nico", "list_task_run_targets", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.ListTaskRunTargetsActivity, activity.RegisterOptions{Name: "nico/list_task_run_targets"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.list_task_run_targets(\"hall-2\", \"run-2\", \"site-2\", status=nico.TARGET_STATUS_FAILED, phase_scope=nico.PHASE_SCOPE_CURRENT_AND_COMPLETED, page_number=2, page_size=5)\n")
	if err != nil {
		t.Fatalf("list_task_run_targets binding: %v", err)
	}
	if got, ok := result.([]any); !ok || len(got) != 1 || got[0].(*TaskRunTarget).ID != "target-2" || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestListTaskRunTargetsBindingRejectsInvalidIdentityWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"missing run id": "def main():\n    return nico.list_task_run_targets(\"hall-1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{activities: a, listTaskRunTargetsActFn: temporalutil.NewExecuteActivityFunc[ListTaskRunTargetsArgs, ListTaskRunTargetsResult](
				"nico", "list_task_run_targets", nil, temporalutil.DefaultFastTimeout,
			)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.ListTaskRunTargetsActivity, activity.RegisterOptions{Name: "nico/list_task_run_targets"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("list_task_run_targets succeeded, want identity error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

func TestListTaskRunTargetsBindingConvertsNICoNullToEmptyList(t *testing.T) {
	client := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "null") })
	a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
	m := &Module{activities: a, listTaskRunTargetsActFn: temporalutil.NewExecuteActivityFunc[ListTaskRunTargetsArgs, ListTaskRunTargetsResult](
		"nico", "list_task_run_targets", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.ListTaskRunTargetsActivity, activity.RegisterOptions{Name: "nico/list_task_run_targets"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.list_task_run_targets(\"hall-1\", \"run-1\", \"site-1\")\n")
	if err != nil {
		t.Fatalf("list_task_run_targets binding: %v", err)
	}
	if got, ok := result.([]any); !ok || len(got) != 0 {
		t.Fatalf("result=%#v, want non-nil empty list", result)
	}
}

func TestListTaskRunTargets_RequestAndResponse(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test org/nico/task/run/run-1/target" {
			t.Errorf("path = %s", r.URL.Path)
		}
		query := r.URL.Query()
		if query.Get("siteId") != "site-1" || query.Get("phaseScope") != PhaseScopeCurrentAndCompletedPhases {
			t.Errorf("query = %v", query)
		}
		fmt.Fprint(w, twoTargets)
	})

	targets, err := c.ListTaskRunTargets(context.Background(), ListTaskRunTargetsArgs{
		RunID: "run-1", SiteID: "site-1", PhaseScope: PhaseScopeCurrentAndCompletedPhases,
	})
	if err != nil {
		t.Fatalf("ListTaskRunTargets: %v", err)
	}
	if len(targets) != 2 || targets[1].Status != TargetStatusFailed {
		t.Fatalf("targets = %#v", targets)
	}
	if targets[1].Message != "bmc update failed" || targets[1].RackID != "rack-2" {
		t.Errorf("failed target = %#v", targets[1])
	}
}

// taskId is null until a target is submitted, which must decode as empty
// rather than erroring.
func TestListTaskRunTargets_NullTaskIDMeansNotSubmitted(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"id":"t1","status":"Pending","taskId":null}]`)
	})

	targets, err := c.ListTaskRunTargets(context.Background(), ListTaskRunTargetsArgs{RunID: "run-1"})
	if err != nil {
		t.Fatalf("ListTaskRunTargets: %v", err)
	}
	if targets[0].TaskID != "" {
		t.Errorf("taskId = %q, want empty", targets[0].TaskID)
	}
	if got := toAnyMap(targets[0].Attrs())["submitted"]; got == nil {
		t.Error("TaskRunTarget.Attrs() missing submitted")
	}
}

func TestListTaskRunTargets_RejectsBadFilters(t *testing.T) {
	for name, args := range map[string]ListTaskRunTargetsArgs{
		"no run id":        {},
		"unknown status":   {RunID: "run-1", Status: TargetStatusUnknown},
		"bogus status":     {RunID: "run-1", Status: "Sideways"},
		"bogus phasescope": {RunID: "run-1", PhaseScope: "everything"},
	} {
		t.Run(name, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
				t.Error("request must not reach NICo")
			})
			if _, err := c.ListTaskRunTargets(context.Background(), args); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

func TestListTaskRunTargetsActivityReturnsNativeTargets(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, twoTargets)
	})
	acts := rackActivities(t, c)

	result, err := executeTestActivity(t, acts.ListTaskRunTargetsActivity, ListTaskRunTargetsArgs{
		DataHall: "dh1",
		RunID:    "run-1", SiteID: "site-1",
	})
	if err != nil {
		t.Fatalf("ListTaskRunTargetsActivity: %v", err)
	}
	if len(result.Targets) != 2 || result.Targets[0].ID != "t1" {
		t.Fatalf("result = %#v", result)
	}
}

func TestListTaskRunTargetsActivityRejectsEmptySiteID(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})
	acts := rackActivities(t, c)

	_, err := executeTestActivity(t, acts.ListTaskRunTargetsActivity, ListTaskRunTargetsArgs{DataHall: "dh1", RunID: "run-1"})
	if err == nil {
		t.Fatal("expected rejection of an empty site id")
	}
	assertApplicationError(t, err, nicoAPIErrorType, true)
}
