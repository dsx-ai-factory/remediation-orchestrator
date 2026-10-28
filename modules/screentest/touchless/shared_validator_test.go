// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func sharedValidatorTest(suite string) suiteTest {
	return suiteTest{
		SuiteName: suite, ScriptName: "example.star", WorkflowName: "dispatch",
		Invocations: validDispatchBuildInput().Invocations,
	}
}

func TestDispatchSuiteIdentityPreservesLegacyNames(t *testing.T) {
	legacy := suiteTest{SuiteName: "smoke", ScriptName: "example.star", WorkflowName: "dispatch"}
	if got := legacy.name(); got != "example.star/dispatch" {
		t.Fatalf("legacy identity = %q, want the original script/workflow identity", got)
	}
	seen := map[string]bool{legacy.name(): true}
	for _, suite := range []string{"smoke", "SMOKE", "full", `a[phase="b"]`, "two words"} {
		test := sharedValidatorTest(suite)
		if seen[test.name()] {
			t.Fatalf("suite %q reused identity %q", suite, test.name())
		}
		seen[test.name()] = true
		if test.validatorName() != legacy.validatorName() {
			t.Errorf("suite %q changed validator identity", suite)
		}
		// Changing catalog content must not create a second suite budget.
		changed := test
		changed.Invocations = test.Invocations[:1]
		if changed.name() != test.name() {
			t.Errorf("suite %q identity changed with its invocation count", suite)
		}
	}
}

func TestDispatchSuitesKeepIndependentTickSnapshots(t *testing.T) {
	cluster := newFakeCluster()
	module := New(cluster.deps())
	smoke, full := sharedValidatorTest("smoke"), sharedValidatorTest("full")
	nodes := []NodeRef{{Hostname: "node-a", DatacenterNodeID: "registry-a"}}
	cluster.withTestStatus(smoke.name(), "registry-a", nodeTestStatus{LatestEvent: EventPassed, NumberOfRuns: 1})
	tick := &TickContext{
		scope: liveScope(t),
		deps:  cluster.deps(),
		memo:  tickMemo{testStatuses: map[string]*testStatusMemo{}},
	}
	reads, err := module.phaseEvidenceRaw(nil, tick, []suiteTest{smoke, full}, nodes)
	if err != nil {
		t.Fatal(err)
	}
	if len(reads) != 2 || reads[0].Statuses["registry-a"].LatestEvent != EventPassed || len(reads[1].Statuses) != 0 {
		t.Fatalf("reads = %+v, want smoke passed and full unrun", reads)
	}
	if len(cluster.statusReads) != 2 || len(tick.memo.testStatuses) != 2 {
		t.Fatalf("reads = %v, memo entries = %d; want an independent snapshot per suite", cluster.statusReads, len(tick.memo.testStatuses))
	}
	phase := phaseSpec{Name: pipeline.PhaseMNST, MaxTestRuns: 3}
	snapshots, err := planPhaseEvidence(phase, nodes, reads, nil, failureRoute{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 1 || snapshots[0].LatestEvent == EventPassed {
		t.Fatalf("snapshots = %+v, want the unrun suite to prevent a combined pass", snapshots)
	}
	if testNeedsRun(smoke, reads[0].Statuses, nodes, 3) || !testNeedsRun(full, reads[1].Statuses, nodes, 3) {
		t.Fatal("want only the unrun full suite to need a launch")
	}
	cluster.withTestStatus(full.name(), "registry-a", nodeTestStatus{LatestEvent: EventFailed, NumberOfRuns: 3})
	within, err := module.phaseEvidenceRaw(nil, tick, []suiteTest{full}, nodes)
	if err != nil || len(within) != 1 || len(within[0].Statuses) != 0 || len(cluster.statusReads) != 2 {
		t.Fatalf("same-tick reads = %+v, error = %v; want the original unrun snapshot without another read", within, err)
	}
	nextTick := &TickContext{scope: liveScope(t), deps: cluster.deps(), memo: tickMemo{testStatuses: map[string]*testStatusMemo{}}}
	next, err := module.phaseEvidenceRaw(nil, nextTick, []suiteTest{smoke, full}, nodes)
	if err != nil || len(next) != 2 || next[1].Statuses["registry-a"].NumberOfRuns != 3 || next[0].Statuses["registry-a"].NumberOfRuns != 1 {
		t.Fatalf("next-tick reads = %+v, error = %v; want independent refreshed attempt counts", next, err)
	}
}

func TestDispatchPlanningKeepsOnlyTheOwedSuite(t *testing.T) {
	smoke, full := sharedValidatorTest("smoke"), sharedValidatorTest("full")
	for _, combine := range []int{1, 2} {
		t.Run(fmt.Sprintf("combine_%d", combine), func(t *testing.T) {
			phase := phaseSpec{Name: pipeline.PhaseMNST, LaunchMode: pipeline.LaunchModeAvailable, LaunchCombine: combine, LaunchUnit: groupingUnitDomain}
			due := map[string]*dueLaunches{
				"group-a": {cohort: []NodeRef{{Hostname: "node-a", DatacenterNodeID: "registry-a"}}, testNames: map[string]bool{full.name(): true}},
				"group-b": {cohort: []NodeRef{{Hostname: "node-b", DatacenterNodeID: "registry-b"}}, testNames: map[string]bool{full.name(): true}},
			}
			batch, err := planDispatch(phase, []suiteTest{smoke, full}, []string{"group-a", "group-b"}, []string{"group-a", "group-b"}, due, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(batch.actions) != 1 || batch.actions[0].SuiteName != full.SuiteName || batch.actions[0].testName() != full.name() {
				t.Fatalf("actions = %+v, want only full with the same identity as its evidence", batch.actions)
			}
		})
	}
}

func TestDispatchWorkflowNamingUsesSuiteAndPreservesRecordedNames(t *testing.T) {
	suites := []string{"smoke", "full", "smoke"}
	run := func(runID string, legacyNaming bool) []startCall {
		t.Helper()
		module := &fakeScreentest{declaredLaunchArgs: map[testIdentity][]string{
			{scriptName: "example.star", workflowName: "dispatch"}: {dispatchContractLaunchArg},
		}}
		launcher := newScreentestLauncher(module, validBindings())
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		if legacyNaming {
			env.OnGetVersion(dispatchWorkflowNamingChangeID, workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
		}
		env.ExecuteWorkflow(func(ctx workflow.Context) error {
			workflow.GetInfo(ctx).WorkflowExecution.RunID = runID
			for _, suite := range suites {
				test := sharedValidatorTest(suite)
				if err := launcher.ResolveTests(ctx, pipeline.PhaseSNST, []suiteTest{test}); err != nil {
					return err
				}
				req := launchRequest()
				req.TestScriptName, req.TestWorkflowName = test.ScriptName, test.WorkflowName
				req.SuiteName, req.Invocations = test.SuiteName, test.Invocations
				if _, err := launcher.Launch(ctx, liveScope(t), req); err != nil {
					return err
				}
			}
			return nil
		})
		if err := env.GetWorkflowError(); err != nil {
			t.Fatalf("workflow: %v", err)
		}
		if !slices.Equal(module.resolves, []string{"example.star/dispatch"}) {
			t.Fatalf("resolved = %v, want the shared validator loaded once", module.resolves)
		}
		if len(module.started) != len(suites) {
			t.Fatalf("started = %d, want %d launch attempts", len(module.started), len(suites))
		}
		return module.started
	}
	first := run(dispatchTestRunID, false)
	legacy := run(dispatchTestRunID, true)
	for i, launch := range first {
		if launch.PhaseName != suites[i] {
			t.Errorf("attempt %d phase = %q, want %q", i, launch.PhaseName, suites[i])
		}
		if want := liveScope(t).Scope().EntrypointName; launch.WorkflowIDPipelineName != want {
			t.Errorf("attempt %d workflow ID pipeline = %q, want %q", i, launch.WorkflowIDPipelineName, want)
		}
		if legacy[i].WorkflowIDPipelineName != "" {
			t.Errorf("recorded attempt %d changed its workflow naming", i)
		}
	}
}

func TestSharedDispatchValidatorRemainsGuardedUntilSuiteResets(t *testing.T) {
	suites := map[string][]suiteTest{
		"smoke": {sharedValidatorTest("smoke")},
		"full":  {sharedValidatorTest("full")},
	}
	for _, phases := range [][]phaseSpec{
		{{Name: pipeline.PhaseSNST, Suites: []string{"smoke", "full"}}},
		{{Name: pipeline.PhaseSNST, Suites: []string{"smoke"}}, {Name: pipeline.PhaseMNST, Suites: []string{"full"}}},
	} {
		if err := validateSuiteCoverage("example", phases, suites); err == nil || !strings.Contains(err.Error(), "suite-aware resets are required") {
			t.Fatalf("phases = %+v, error = %v; want the outstanding reset limitation named", phases, err)
		}
	}
}

func TestDispatchLaunchRequiresSuiteIdentity(t *testing.T) {
	for _, suite := range []string{"", " \t "} {
		req := launchRequest()
		req.SuiteName, req.Invocations = suite, sharedValidatorTest("smoke").Invocations
		if err := validateLaunchRequest(req); err == nil || !strings.Contains(err.Error(), "names no suite") {
			t.Errorf("suite %q: error = %v, want an unscoped dispatch refused", suite, err)
		}
	}
}
