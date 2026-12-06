// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func TestResolveEventWithRendererUsesPostActionContextBeforeDefaultRendering(t *testing.T) {
	cluster := mcs.NewClusterState("node-1")
	cluster.RegisterRenderer(mcs.ActionObservation, func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		return mcs.CommandResponse{Stdout: "builtin\n"}, true, nil
	})
	scenario, parseErr := mcs.ParseScenarioConfig([]byte(`
id = "render-hook"
initial_state = "triage"
total_checks = 7

[node_state]
failing_checks = ["check.clear", "check.keep"]

[commands]
"repair-probe" = "silent_success"

[[action]]
name = "repair"
kind = "observation.command"
from = ["triage"]
to = "recovered"
commands_any = ["repair-probe"]
clear_checks = ["check.clear"]
record_attempt = "repair"
`))
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	if injectErr := cluster.InjectScenario("node-1", scenario); injectErr != nil {
		t.Fatal(injectErr)
	}

	var rendered mcs.RenderContext
	response, err := cluster.ResolveEventWithRenderer(mcs.ClassifySSHCommand("node-1", "repair-probe"), func(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		rendered = ctx
		return mcs.CommandResponse{Stdout: "custom\n", Stderr: "diagnostic\n", ExitCode: 3}, true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if response.Stdout != "custom\n" || response.Stderr != "diagnostic\n" || response.ExitCode != 3 {
		t.Fatalf("response = %+v, want complete custom response", response)
	}
	if rendered.Node.State != "recovered" || rendered.Node.IsCheckFailing("check.clear") || !rendered.Node.IsCheckFailing("check.keep") {
		t.Fatalf("renderer node = %+v, want post-action recovered state", rendered.Node)
	}
	if rendered.Scenario != scenario || rendered.Scenario.TotalChecks != 7 || rendered.Mode != mcs.CommandModeSilentSuccess {
		t.Fatalf("renderer scenario/mode = %+v / %q", rendered.Scenario, rendered.Mode)
	}
	if !rendered.Action.Matched || !rendered.Action.Succeeded || rendered.Action.Name != "repair" || response.Action != rendered.Action {
		t.Fatalf("renderer action = %+v, response action = %+v, want successful repair", rendered.Action, response.Action)
	}
	if rendered.Node.Attempts["repair"] != 1 {
		t.Fatalf("repair attempts = %d, want exactly one state update", rendered.Node.Attempts["repair"])
	}

	event := mcs.ClassifySSHCommand("node-1", "probe")
	want, err := cluster.ResolveEvent(event)
	if err != nil {
		t.Fatal(err)
	}
	response, err = cluster.ResolveEventWithRenderer(event, func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		return mcs.CommandResponse{Stdout: "ignored\n"}, false, nil
	})
	if err != nil || response != want || response.Stdout != "builtin\n" {
		t.Fatalf("fallthrough response = %+v, error = %v, want %+v", response, err, want)
	}

	response, err = cluster.ResolveEventWithRenderer(event, func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		return mcs.CommandResponse{}, true, nil
	})
	if err != nil || response.Stdout != "" || response.Stderr != "" || response.ExitCode != 0 {
		t.Fatalf("empty override response = %+v, error = %v", response, err)
	}

	renderErr := errors.New("render callback failed")
	_, err = cluster.ResolveEventWithRenderer(event, func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		return mcs.CommandResponse{}, false, fmt.Errorf("render: %w", renderErr)
	})
	if !errors.Is(err, renderErr) {
		t.Fatalf("renderer error = %v, want errors.Is(..., %v)", err, renderErr)
	}
}

func TestResolveEventWithRendererKeepsConcurrentNodeSnapshot(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		testRendererConcurrentSnapshot(t, nil)
	})
	t.Run("selected", func(t *testing.T) {
		testRendererConcurrentSnapshot(t, []string{"node-1", "node-2"})
	})
}

func testRendererConcurrentSnapshot(t *testing.T, snapshotNodeIDs []string) {
	t.Helper()
	cluster := mcs.NewClusterState("node-1", "node-2")
	if snapshotNodeIDs != nil {
		cluster.AddNode("excluded")
	}
	if serialErr := cluster.SetNodeSerial("node-1", "serial-1"); serialErr != nil {
		t.Fatal(serialErr)
	}
	if partitionsErr := cluster.SetNodePartitions("node-2", []string{"before"}); partitionsErr != nil {
		t.Fatal(partitionsErr)
	}
	scenario, parseErr := mcs.ParseScenarioConfig([]byte(`
id = "render-snapshot"
initial_state = "triage"
total_checks = 7

[[action]]
name = "first"
kind = "observation.command"
from = ["triage"]
to = "first-done"
commands_any = ["first-step"]

[[action]]
name = "second"
kind = "observation.command"
from = ["first-done"]
to = "second-done"
commands_any = ["second-step"]
`))
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	if injectErr := cluster.InjectScenario("node-1", scenario); injectErr != nil {
		t.Fatal(injectErr)
	}
	if err := cluster.InjectScenario("node-2", &mcs.Scenario{
		ID: "peer-snapshot", InitialState: "before", TotalChecks: 20,
		Actions: []mcs.Action{{Name: "clear", Kind: mcs.ActionObservation, From: []mcs.StateID{"before"}, To: "after", CommandsAny: []string{"clear-peer"}, ClearScenario: true}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, reservationErr := cluster.ResolveCommand("node-1", "scontrol create ReservationName=before Nodes=node-2"); reservationErr != nil {
		t.Fatal(reservationErr)
	}

	contextReady := make(chan mcs.RenderContext, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRenderer := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseRenderer()
	firstDone := make(chan error, 1)
	go func() {
		_, resolveErr := cluster.ResolveEventWithRenderer(mcs.ClassifySSHCommand("node-1", "first-step"), func(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
			contextReady <- ctx
			select {
			case <-release:
				return mcs.CommandResponse{}, true, nil
			case <-time.After(10 * time.Second):
				return mcs.CommandResponse{}, false, errors.New("timed out waiting for renderer release")
			}
		}, snapshotNodeIDs...)
		firstDone <- resolveErr
	}()
	var firstContext mcs.RenderContext
	select {
	case firstContext = <-contextReady:
	case <-time.After(5 * time.Second):
		t.Fatal("renderer never received its context")
	}

	// The callback remains blocked throughout these mutations. A renderer must
	// not retain the cluster lock or prevent another command from progressing.
	mutationsDone := make(chan error, 1)
	go func() {
		if _, secondErr := cluster.ResolveCommand("node-1", "second-step"); secondErr != nil {
			mutationsDone <- secondErr
			return
		}
		if _, err := cluster.ResolveCommand("node-2", "clear-peer"); err != nil {
			mutationsDone <- err
			return
		}
		if node, _ := cluster.GetNode("node-2"); node.ScenarioID != "" || node.ScenarioTotalChecks != 0 {
			mutationsDone <- fmt.Errorf("cleared peer retained scenario metadata: %+v", node)
			return
		}
		if err := cluster.InjectScenario("node-2", &mcs.Scenario{ID: "replacement", InitialState: "after", TotalChecks: 30}); err != nil {
			mutationsDone <- err
			return
		}
		if partitionsErr := cluster.SetNodePartitions("node-2", []string{"after"}); partitionsErr != nil {
			mutationsDone <- partitionsErr
			return
		}
		cluster.AddNode("node-3")
		_, reservationErr := cluster.ResolveCommand("node-1", "scontrol delete ReservationName=before")
		if reservationErr == nil {
			_, reservationErr = cluster.ResolveCommand("node-1", "scontrol create ReservationName=later Nodes=node-1")
		}
		mutationsDone <- reservationErr
	}()
	select {
	case mutationErr := <-mutationsDone:
		if mutationErr != nil {
			t.Fatal(mutationErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("another command could not progress while the renderer was blocked")
	}

	if firstContext.Node.State != "first-done" || firstContext.Action.Name != "first" {
		t.Fatalf("first context = state %q action %+v", firstContext.Node.State, firstContext.Action)
	}
	if firstContext.Node.ScenarioID != "render-snapshot" || firstContext.Node.ScenarioTotalChecks != 7 {
		t.Fatalf("command snapshot lost its scenario metadata: %+v", firstContext.Node)
	}
	nodes := firstContext.Nodes()
	if len(nodes) != 2 {
		t.Fatalf("snapshot nodes = %+v, want two nodes", nodes)
	}
	for _, node := range nodes {
		if node.ID == "node-1" && node.State != "first-done" {
			t.Fatalf("snapshot node-1 state = %q", node.State)
		}
		if node.ID == "node-2" && !slices.Equal(node.Partitions, []string{"before"}) {
			t.Fatalf("snapshot node-2 partitions = %v", node.Partitions)
		}
		if node.ID == "node-2" && (node.ScenarioID != "peer-snapshot" || node.ScenarioTotalChecks != 20) {
			t.Fatalf("peer snapshot read replacement scenario metadata: %+v", node)
		}
	}
	page, offset := firstContext.NodesPage("serial-1", 1)
	_, wantOffset := cluster.ListNodesPage("serial-1", 1)
	if offset != wantOffset || len(page) != 1 || page[0].ID != "node-2" || !slices.Equal(page[0].Partitions, []string{"after"}) {
		t.Fatalf("live page = %+v offset %d, want updated node-2 at offset %d", page, offset, wantOffset)
	}
	if page[0].ScenarioID != "replacement" || page[0].ScenarioTotalChecks != 30 {
		t.Fatalf("live page lost replacement scenario metadata: %+v", page[0])
	}
	reservations := firstContext.Reservations()
	if len(reservations) != 1 || reservations[0].Name != "later" || !reservations[0].Nodes["node-1"] {
		t.Fatalf("first reservation read = %+v, want the new later reservation", reservations)
	}
	if node, _ := cluster.GetNode("node-1"); node.State != "second-done" {
		t.Fatalf("live node state = %q, want second-done", node.State)
	}
	if _, exists := cluster.GetReservation("later"); !exists {
		t.Fatal("live cluster is missing the later reservation")
	}
	// Release only after checking the snapshot and live state concurrently.
	select {
	case firstErr := <-firstDone:
		t.Fatalf("renderer returned before release: %v", firstErr)
	default:
	}
	releaseRenderer()
	select {
	case firstErr := <-firstDone:
		if firstErr != nil {
			t.Fatal(firstErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("renderer did not finish after release")
	}
}

func TestResolveEventWithRendererSnapshotMutationDoesNotChangeCluster(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		testRendererSnapshotMutation(t, nil)
	})
	t.Run("selected", func(t *testing.T) {
		testRendererSnapshotMutation(t, []string{"node-1"})
	})
}

func testRendererSnapshotMutation(t *testing.T, snapshotNodeIDs []string) {
	t.Helper()
	cluster := mcs.NewClusterState("node-1")
	scenario := &mcs.Scenario{
		ID:           "snapshot-isolation",
		InitialState: "triage",
		NodeState: mcs.NodeTemplate{
			Faults:       []mcs.Fault{{ID: "fault", Metadata: map[string]string{"severity": "initial"}}},
			FailedDetail: []mcs.HealthcheckFailure{{Name: "check", Errors: []string{"initial"}}},
		},
	}
	if injectErr := cluster.InjectScenario("node-1", scenario); injectErr != nil {
		t.Fatal(injectErr)
	}
	_, err := cluster.ResolveEventWithRenderer(mcs.ClassifySSHCommand("node-1", "probe"), func(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		ctx.Node.Faults["fault"].Metadata["severity"] = "node override"
		ctx.Node.FailedDetails["check"].Errors[0] = "node override"
		nodes := ctx.Nodes()
		if nodes[0].Faults["fault"].Metadata["severity"] != "initial" || nodes[0].FailedDetails["check"].Errors[0] != "initial" {
			return mcs.CommandResponse{}, false, errors.New("current-node snapshot mutated all-node snapshot")
		}
		nodes[0].Faults["fault"].Metadata["severity"] = "nodes override"
		nodes[0].FailedDetails["check"].Errors[0] = "nodes override"
		return mcs.CommandResponse{}, true, nil
	}, snapshotNodeIDs...)
	if err != nil {
		t.Fatal(err)
	}
	node, _ := cluster.GetNode("node-1")
	if node.Faults["fault"].Metadata["severity"] != "initial" || node.FailedDetails["check"].Errors[0] != "initial" {
		t.Fatalf("callback changed live node: %+v", node)
	}
}

func TestResolveEventWithRendererSelectsSnapshotNodes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		selection []string
		want      []string
	}{
		{name: "omitted preserves full snapshot", want: []string{"node-1", "node-2", "node-3"}},
		{name: "only declared nodes", selection: []string{"node-3", "node-2"}, want: []string{"node-2", "node-3"}},
		{name: "duplicate nodes", selection: []string{"node-2", "node-2"}, want: []string{"node-2"}},
		{name: "explicit empty selection", selection: []string{}, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster := mcs.NewClusterState("node-1", "node-2", "node-3")
			_, err := cluster.ResolveEventWithRenderer(mcs.ClassifySSHCommand("node-1", "probe"), func(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
				cluster.AddNode("later")
				if ctx.Node.ID != "node-1" {
					t.Errorf("command node = %q, want node-1 independently of selection", ctx.Node.ID)
				}
				var ids []string
				for _, node := range ctx.Nodes() {
					ids = append(ids, node.ID)
				}
				slices.Sort(ids)
				if !slices.Equal(ids, tc.want) {
					t.Errorf("snapshot node IDs = %v, want %v", ids, tc.want)
				}
				page, offset := ctx.NodesPage("", 0)
				if offset != 0 || len(page) != 4 {
					t.Errorf("live page = %+v offset %d, want all four nodes regardless of snapshot scope", page, offset)
				}
				return mcs.CommandResponse{}, true, nil
			}, tc.selection...)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResolveEventWithRendererRejectsUnknownSnapshotNodeBeforeAction(t *testing.T) {
	cluster := mcs.NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", &mcs.Scenario{
		ID: "validate-selection", InitialState: "before",
		Actions: []mcs.Action{{Name: "probe", Kind: mcs.ActionObservation, From: []mcs.StateID{"before"}, To: "after", RecordAttempt: "probe"}},
	}); err != nil {
		t.Fatal(err)
	}
	called := false
	_, err := cluster.ResolveEventWithRenderer(mcs.ClassifySSHCommand("node-1", "probe"), func(mcs.RenderContext) (mcs.CommandResponse, bool, error) {
		called = true
		return mcs.CommandResponse{}, true, nil
	}, "node-1", "missing")
	if err == nil {
		t.Fatal("unknown snapshot node was accepted")
	}
	node, _ := cluster.GetNode("node-1")
	if called || node.State != "before" || node.Attempts["probe"] != 0 {
		t.Fatalf("invalid selection executed callback or action: called=%v node=%+v", called, node)
	}
}

func TestResolveEventWithRendererFallbackKeepsOrdinaryContext(t *testing.T) {
	for _, tc := range []struct {
		name      string
		selection []string
		want      []string
	}{
		{name: "default", want: []string{"node-1", "node-2"}},
		{name: "subset", selection: []string{"node-2"}, want: []string{"node-2"}},
		{name: "empty", selection: []string{}, want: []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cluster := mcs.NewClusterState("node-1", "node-2")
			if err := cluster.SetNodePartitions("node-2", []string{"before"}); err != nil {
				t.Fatal(err)
			}
			if err := cluster.InjectScenario("node-1", &mcs.Scenario{
				ID: "renderer-fallback", InitialState: "before",
				Actions: []mcs.Action{
					{Name: "first", Kind: mcs.ActionObservation, From: []mcs.StateID{"before"}, To: "once", RecordAttempt: "probe"},
					{Name: "second", Kind: mcs.ActionObservation, From: []mcs.StateID{"once"}, To: "twice", RecordAttempt: "probe"},
				},
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := cluster.ResolveCommand("node-2", "scontrol create ReservationName=before Nodes=node-2"); err != nil {
				t.Fatal(err)
			}
			defaultCalls := 0
			cluster.RegisterRenderer(mcs.ActionObservation, func(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
				defaultCalls++
				if ctx.Node.State != "once" || ctx.Action.To != "once" || len(ctx.Nodes()) != 3 {
					t.Errorf("fallback lost command context or full live listing: node=%+v action=%+v nodes=%+v", ctx.Node, ctx.Action, ctx.Nodes())
				}
				for _, node := range ctx.Nodes() {
					if node.ID == "node-2" && !slices.Equal(node.Partitions, []string{"after"}) {
						t.Errorf("fallback node partitions = %v, want live value", node.Partitions)
					}
				}
				page, offset := ctx.NodesPage("node-1", 2)
				if offset != 1 || len(page) != 2 || page[0].ID != "node-2" || page[1].ID != "node-3" || !slices.Equal(page[0].Partitions, []string{"after"}) {
					t.Errorf("fallback page = %+v offset %d, want full live inventory", page, offset)
				}
				reservations := ctx.Reservations()
				if len(reservations) != 1 || reservations[0].Name != "later" || !reservations[0].Nodes["node-3"] {
					t.Errorf("fallback reservations = %+v, want live reservation", reservations)
				}
				return mcs.CommandResponse{Stdout: "ordinary\n"}, true, nil
			})
			response, err := cluster.ResolveEventWithRenderer(mcs.ClassifySSHCommand("node-1", "probe"), func(ctx mcs.RenderContext) (mcs.CommandResponse, bool, error) {
				reservations := ctx.Reservations()
				if len(reservations) != 1 || reservations[0].Name != "before" {
					t.Fatalf("first callback reservation read = %+v, want before", reservations)
				}
				if err := cluster.SetNodePartitions("node-2", []string{"after"}); err != nil {
					return mcs.CommandResponse{}, false, err
				}
				cluster.AddNode("node-3")
				if _, err := cluster.ResolveCommand("node-2", "scontrol delete ReservationName=before"); err != nil {
					return mcs.CommandResponse{}, false, err
				}
				if _, err := cluster.ResolveCommand("node-2", "scontrol create ReservationName=later Nodes=node-3"); err != nil {
					return mcs.CommandResponse{}, false, err
				}
				if ctx.Node.State != "once" || ctx.Node.Attempts["probe"] != 1 {
					t.Errorf("callback command node = %+v, want post-action state", ctx.Node)
				}
				checkSnapshot := func(nodes []mcs.NodeState) {
					var ids []string
					for _, node := range nodes {
						ids = append(ids, node.ID)
						if node.ID == "node-1" && node.State != "once" {
							t.Errorf("callback node-1 state = %q, want post-action state", node.State)
						}
						if node.ID == "node-2" && !slices.Equal(node.Partitions, []string{"before"}) {
							t.Errorf("callback node partitions = %v, want frozen value", node.Partitions)
						}
					}
					slices.Sort(ids)
					if !slices.Equal(ids, tc.want) {
						t.Errorf("callback snapshot nodes = %v, want %v", ids, tc.want)
					}
				}
				checkSnapshot(ctx.Nodes())
				reservations = ctx.Reservations()
				if len(reservations) != 1 || reservations[0].Name != "before" || !reservations[0].Nodes["node-2"] {
					t.Errorf("callback reservations = %+v, want cached first read", reservations)
				}
				return mcs.CommandResponse{}, false, nil
			}, tc.selection...)
			if err != nil || response.Stdout != "ordinary\n" || defaultCalls != 1 {
				t.Fatalf("response=%+v error=%v default calls=%d", response, err, defaultCalls)
			}
			node, _ := cluster.GetNode("node-1")
			if node.State != "once" || node.Attempts["probe"] != 1 {
				t.Errorf("fallback repeated action: %+v", node)
			}
		})
	}
}

func TestUnmatchedCommandStderrNamesOnlyTheProgram(t *testing.T) {
	for _, tc := range []struct {
		policy mcs.UnmatchedCommandPolicy
		stderr string
		exit   int
	}{
		{mcs.UnmatchedCommandFail, "unmatched simulator command: curl\n", 127},
		{mcs.UnmatchedCommandWarn, "warning: unmatched simulator command: curl\n", 0},
	} {
		t.Run(string(tc.policy), func(t *testing.T) {
			cluster := mcs.NewClusterState("node-1")
			if err := cluster.InjectScenario("node-1", &mcs.Scenario{ID: "unmatched", InitialState: "idle", UnmatchedCommand: tc.policy}); err != nil {
				t.Fatal(err)
			}
			response, err := cluster.ResolveCommand("node-1", "curl -u admin:secret https://bmc")
			if err != nil {
				t.Fatal(err)
			}
			if response.Stderr != tc.stderr || response.ExitCode != tc.exit {
				t.Errorf("response = %+v, want stderr %q and exit %d", response, tc.stderr, tc.exit)
			}
		})
	}
}
