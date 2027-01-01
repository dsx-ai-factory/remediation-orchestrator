// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"strings"
	"testing"
	"time"

	. "github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func ptr(value float64) *float64 {
	return &value
}

func coreIMEXScenario() *Scenario {
	return &Scenario{
		ID:                  "imex-failure",
		InitialState:        "triage",
		RecoveryProbability: ptr(1.0),
		NodeState: NodeTemplate{
			SlurmState:    SlurmDrained,
			DrainReason:   "[FACT] hw_drv_gpu_imex_topo: imex topology check failed",
			GPUCount:      4,
			GPUModel:      "NVIDIA GB200",
			FailingChecks: []string{"hw_drv_gpu_imex_topo"},
			Faults: []Fault{{
				ID:        "service.nvidia_imex.wedged",
				Kind:      "service",
				Component: "nvidia-imex",
			}},
		},
		Actions: []Action{{
			Name:          "restart imex service",
			Kind:          ActionServiceRestart,
			From:          []StateID{"triage"},
			To:            "post_imex_restart",
			Service:       "nvidia-imex",
			CommandsAny:   []string{"systemctl restart nvidia-imex"},
			RequireFaults: []string{"service.nvidia_imex.wedged"},
			ClearFaults:   []string{"service.nvidia_imex.wedged"},
			ClearChecks:   []string{"hw_drv_gpu_imex_topo"},
			RecordAttempt: "imex_restart",
		}},
	}
}

func coreIMEXSequenceScenario() *Scenario {
	scenario := coreIMEXScenario()
	action := &scenario.Actions[0]
	action.CommandsAny = nil
	action.CommandSequences = [][]string{{
		"systemctl stop nvidia-imex",
		"systemctl start nvidia-imex",
	}}
	return scenario
}

func coreIMEXBreakfixScenario() *Scenario {
	scenario := coreIMEXScenario()
	scenario.ID = "imex-breakfix"
	scenario.InitialState = "imex_reset"
	scenario.Actions[0].From = []StateID{"imex_reset"}
	scenario.Actions[0].To = "standard_validation"
	scenario.NodeState.Reservations = []string{"oos_triage_breakfix"}
	scenario.Actions = append(scenario.Actions,
		Action{
			Name:        "run validation healthcheck",
			Kind:        ActionHealthcheck,
			From:        []StateID{"standard_validation"},
			To:          "send_to_production",
			CommandsAny: []string{"healthcheck"},
			OnSuccess: Effects{
				RecordAttempt: "healthcheck",
			},
			OnFailure: Effects{
				To:            "triage",
				RecordAttempt: "healthcheck",
			},
		},
		Action{
			Name:        "resume repaired node",
			Kind:        ActionSlurmResume,
			From:        []StateID{"send_to_production"},
			To:          "returned_to_production",
			CommandsAny: []string{"RESUME"},
			OnSuccess: Effects{
				SetSlurmState:      SlurmIdle,
				ClearDrainReason:   true,
				RemoveReservations: []string{"oos_triage_breakfix"},
				ClearAllFaults:     true,
				ClearAllChecks:     true,
				ClearScenario:      true,
			},
		},
	)
	return scenario
}

func TestCoreInjectScenarioSetsInitialState(t *testing.T) {
	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", coreIMEXScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	node, ok := cluster.GetNode("node-1")
	if !ok {
		t.Fatal("node-1 not found")
	}
	if node.State != "triage" {
		t.Fatalf("State = %q, want triage", node.State)
	}
	if !node.HasFault("service.nvidia_imex.wedged") {
		t.Fatal("IMEX service fault should be present")
	}
	if !node.IsCheckFailing("hw_drv_gpu_imex_topo") {
		t.Fatal("IMEX healthcheck should be failing")
	}
}

func TestCoreActionAppliesSuccessEffects(t *testing.T) {
	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", coreIMEXScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo systemctl restart nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if !result.Matched || !result.Succeeded {
		t.Fatalf("result = %+v, want matched successful action", result)
	}

	node, _ := cluster.GetNode("node-1")
	if node.State != "post_imex_restart" {
		t.Fatalf("State = %q, want post_imex_restart", node.State)
	}
	if node.HasFault("service.nvidia_imex.wedged") {
		t.Fatal("IMEX service fault should be cleared")
	}
	if node.IsCheckFailing("hw_drv_gpu_imex_topo") {
		t.Fatal("IMEX healthcheck should be cleared")
	}
}

func TestCoreActionSetsAndClearsSlurmFlags(t *testing.T) {
	scenario := coreIMEXScenario()
	scenario.NodeState.SlurmState = SlurmDown
	scenario.NodeState.SlurmFlags = []SlurmFlag{"COMPLETING"}
	scenario.Actions[0].OnSuccess.SetSlurmState = SlurmIdle
	scenario.Actions[0].OnSuccess.SetSlurmFlags = []SlurmFlag{"PLANNED"}
	scenario.Actions[0].OnSuccess.ClearSlurmFlags = []SlurmFlag{"COMPLETING"}

	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}
	if _, err := cluster.ApplySSHCommand("node-1", "sudo systemctl restart nvidia-imex"); err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}

	node, _ := cluster.GetNode("node-1")
	if node.SlurmState != SlurmIdle || node.SlurmFlags["COMPLETING"] || !node.SlurmFlags["PLANNED"] {
		t.Fatalf("slurm state = %q flags %v, want idle with PLANNED and without COMPLETING", node.SlurmState, node.SlurmFlags)
	}
}

func TestCoreActionClearScenarioOnlyDeletesAppliedOutcome(t *testing.T) {
	scenario := coreIMEXScenario()
	scenario.OutcomeMode = OutcomeModeFixedFailure
	scenario.Actions[0].ClearScenario = true
	scenario.Actions[0].OnFailure = Effects{
		RecordAttempt: "imex_restart",
	}

	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "sudo systemctl restart nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if !result.Matched || result.Succeeded {
		t.Fatalf("result = %+v, want matched failed action", result)
	}

	node, _ := cluster.GetNode("node-1")
	if node.ScenarioID != scenario.ID {
		t.Fatalf("ScenarioID = %q, want active scenario after failure", node.ScenarioID)
	}
	if node.State != "triage" {
		t.Fatalf("State = %q, want triage after failure", node.State)
	}
	if node.Attempts["imex_restart"] != 1 {
		t.Fatalf("imex_restart attempts = %d, want 1", node.Attempts["imex_restart"])
	}

	if _, err := cluster.ApplySSHCommand("node-1", "hostname"); err != nil {
		t.Fatalf("scenario should remain available after failed action: %v", err)
	}
}

func TestCoreCommandSequenceIgnoresServiceMismatch(t *testing.T) {
	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", coreIMEXSequenceScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "systemctl stop slurmd")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if result.Matched {
		t.Fatalf("result = %+v, want no match for wrong service", result)
	}

	result, err = cluster.ApplySSHCommand("node-1", "systemctl start nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if result.Matched {
		t.Fatalf("result = %+v, sequence should not complete from wrong-service progress", result)
	}

	node, _ := cluster.GetNode("node-1")
	if node.State != "triage" {
		t.Fatalf("State = %q, want triage", node.State)
	}
	if !node.HasFault("service.nvidia_imex.wedged") {
		t.Fatal("IMEX service fault should still be present")
	}

	if _, err = cluster.ApplySSHCommand("node-1", "systemctl stop nvidia-imex"); err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	result, err = cluster.ApplySSHCommand("node-1", "systemctl start nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if !result.Matched || !result.Succeeded {
		t.Fatalf("result = %+v, want successful sequence match", result)
	}
}

func TestCoreCommandSequenceIgnoresCommandsAllMismatch(t *testing.T) {
	scenario := coreIMEXSequenceScenario()
	scenario.Actions[0].CommandsAll = []string{"sudo systemctl"}

	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", scenario); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	result, err := cluster.ApplySSHCommand("node-1", "systemctl stop nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if result.Matched {
		t.Fatalf("result = %+v, want no match without required sudo pattern", result)
	}

	result, err = cluster.ApplySSHCommand("node-1", "sudo systemctl start nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if result.Matched {
		t.Fatalf("result = %+v, sequence should not complete from command missing commands_all", result)
	}

	if _, err = cluster.ApplySSHCommand("node-1", "sudo systemctl stop nvidia-imex"); err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	result, err = cluster.ApplySSHCommand("node-1", "sudo systemctl start nvidia-imex")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if !result.Matched || !result.Succeeded {
		t.Fatalf("result = %+v, want successful sequence match after commands_all passes", result)
	}
}

func TestCoreDrainReasonContainingReservationIsNotReservationUpdate(t *testing.T) {
	cluster := NewClusterState("node-1")
	command := `scontrol update NodeName=node-1 state=drain reason="in reservation=maint_bar"`

	event := ClassifySSHCommand("node-1", command)
	if event.Kind != ActionSlurmDrain {
		t.Fatalf("Kind = %q, want %q", event.Kind, ActionSlurmDrain)
	}

	if _, err := cluster.ApplySSHCommand("node-1", command); err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}

	node, _ := cluster.GetNode("node-1")
	if node.SlurmState != SlurmDrained {
		t.Fatalf("SlurmState = %q, want drained", node.SlurmState)
	}
	if node.DrainReason != "in reservation=maint_bar" {
		t.Fatalf("DrainReason = %q, want quoted reason", node.DrainReason)
	}
	if _, ok := cluster.GetReservation("maint_bar"); ok {
		t.Fatal("drain reason text should not create a reservation")
	}
}

func TestCoreDrainReadsUnquotedAndSingleQuotedReasons(t *testing.T) {
	cases := []struct {
		command    string
		wantReason string
	}{
		{command: "scontrol update nodename=node-1 reason=maint state=drain", wantReason: "maint"},
		{command: "scontrol update nodename=node-1 state=drain reason='maint window'", wantReason: "maint window"},
	}
	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			cluster := NewClusterState("node-1")
			if _, err := cluster.ApplySSHCommand("node-1", tc.command); err != nil {
				t.Fatalf("ApplySSHCommand failed: %v", err)
			}
			node, _ := cluster.GetNode("node-1")
			if node.SlurmState != SlurmDrained || node.DrainReason != tc.wantReason {
				t.Fatalf("SlurmState = %q, DrainReason = %q, want drained with %q", node.SlurmState, node.DrainReason, tc.wantReason)
			}
		})
	}
}

func TestCoreReasonUpdateKeepsStateAndUnescapesReason(t *testing.T) {
	now := timeNowForTest()
	cluster := NewClusterState("node-1")
	cluster.SetClockForTest(func() time.Time {
		return now
	})
	if _, err := cluster.ApplySSHCommand("node-1", `scontrol update NodeName=node-1 state=drain reason="breakfix"`); err != nil {
		t.Fatalf("ApplySSHCommand drain failed: %v", err)
	}

	// Escape the reason the way Remediation Orchestrator's slurm module does before quoting it.
	want := "[A] Automation \"quoted\" $HOME `cmd` C:\\path; breakfix"
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`").Replace(want)
	command := `scontrol update nodename=node-1 reason="` + escaped + `"`
	if kind := ClassifySSHCommand("node-1", command).Kind; kind != ActionSlurmReasonUpdate {
		t.Fatalf("Kind = %q, want %q", kind, ActionSlurmReasonUpdate)
	}
	now = now.Add(time.Minute)
	if _, err := cluster.ApplySSHCommand("node-1", command); err != nil {
		t.Fatalf("ApplySSHCommand reason update failed: %v", err)
	}

	node, _ := cluster.GetNode("node-1")
	if node.SlurmState != SlurmDrained || !node.SlurmFlags[SlurmFlagDrain] {
		t.Fatalf("SlurmState = %q, flags = %v, want drained", node.SlurmState, node.SlurmFlags)
	}
	if node.DrainReason != want {
		t.Fatalf("DrainReason = %q, want %q", node.DrainReason, want)
	}
	if !node.ReasonChangedAt.Equal(now) {
		t.Fatalf("ReasonChangedAt = %v, want %v", node.ReasonChangedAt, now)
	}
}

func TestCoreReservationUpdateRejectsMixedNodeUnderJobPressure(t *testing.T) {
	cluster := NewClusterState("node-1")
	if err := cluster.CloneSlurmSnapshot([]SlurmNodeSnapshot{{NodeID: "node-1", ScontrolState: []string{"MIXED"}}}, nil); err != nil {
		t.Fatalf("CloneSlurmSnapshot failed: %v", err)
	}
	cluster.SetQueuedJobPressure(true)

	_, err := cluster.ApplySSHCommand("node-1", "scontrol create reservation=maint nodes=node-1")
	if err == nil || !strings.Contains(err.Error(), "Requested nodes are busy") {
		t.Fatalf("ApplySSHCommand err = %v, want Requested nodes are busy", err)
	}
}

func TestCoreReservationUpdateRejectsUnknownReservation(t *testing.T) {
	cluster := NewClusterState("node-1")

	_, err := cluster.ApplySSHCommand("node-1", "scontrol update reservation=maint nodes+=node-1")
	if err == nil || !strings.Contains(err.Error(), "Requested reservation is invalid") {
		t.Fatalf("ApplySSHCommand err = %v, want Requested reservation is invalid", err)
	}
	if _, ok := cluster.GetReservation("maint"); ok {
		t.Fatal("maint reservation should not be created")
	}
	if node, _ := cluster.GetNode("node-1"); node.Reservations["maint"] {
		t.Fatal("node-1 should not join a reservation that does not exist")
	}
}

func TestCoreReservationUpdateRejectsRemovingLastNode(t *testing.T) {
	cluster := NewClusterState("node-1", "node-2")
	if _, err := cluster.ApplySSHCommand("node-1", "scontrol create reservation=maint nodes=node-1,node-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := cluster.ApplySSHCommand("node-1", "scontrol update reservation=maint nodes-=node-1"); err != nil {
		t.Fatal(err)
	}

	_, err := cluster.ApplySSHCommand("node-1", "scontrol update reservation=maint nodes-=node-2")
	if err == nil || !strings.Contains(err.Error(), "Requested reservation is invalid") {
		t.Fatalf("ApplySSHCommand err = %v, want Requested reservation is invalid", err)
	}
	if reservation, _ := cluster.GetReservation("maint"); !reservation.Nodes["node-2"] {
		t.Fatalf("maint nodes = %v, want node-2 kept", reservation.Nodes)
	}
	if node, _ := cluster.GetNode("node-2"); !node.Reservations["maint"] {
		t.Fatal("node-2 should stay in maint")
	}
}

func TestCoreScontrolRejectsUnknownNode(t *testing.T) {
	cluster := NewClusterState("node-1")
	for _, command := range []string{
		"scontrol update nodename=node-1,node-9 state=drain reason=maint",
		"scontrol create reservation=maint nodes=node-1,node-9",
	} {
		_, err := cluster.ApplySSHCommand("node-1", command)
		if err == nil || !strings.Contains(err.Error(), "Invalid node name specified") {
			t.Fatalf("%s: err = %v, want Invalid node name specified", command, err)
		}
	}
	if _, ok := cluster.GetNode("node-9"); ok {
		t.Fatal("node-9 should not be created")
	}
	if node, _ := cluster.GetNode("node-1"); node.SlurmState == SlurmDrained {
		t.Fatal("node-1 should not be drained by a rejected update")
	}
	if _, ok := cluster.GetReservation("maint"); ok {
		t.Fatal("maint reservation should not be created")
	}
}

func TestCoreSlurmUpdateReachesNamedNodeScenario(t *testing.T) {
	cluster := NewClusterState("node-1", "node-2")
	for _, nodeID := range []string{"node-1", "node-2"} {
		scenario := &Scenario{
			ID:           "await-resume",
			InitialState: "drained",
			Actions: []Action{{
				Name: "resume",
				Kind: ActionSlurmResume,
				From: []StateID{"drained"},
				To:   "resumed",
			}},
		}
		if err := cluster.InjectScenario(nodeID, scenario); err != nil {
			t.Fatalf("InjectScenario %s failed: %v", nodeID, err)
		}
	}

	// scontrol runs on node-1 and resumes node-2.
	result, err := cluster.ApplySSHCommand("node-1", "scontrol update nodename=node-2 state=RESUME")
	if err != nil {
		t.Fatalf("ApplySSHCommand failed: %v", err)
	}
	if !result.Matched || result.To != "resumed" {
		t.Fatalf("result = %+v, want matched resume", result)
	}
	if node, _ := cluster.GetNode("node-2"); node.State != "resumed" {
		t.Fatalf("node-2 State = %q, want resumed", node.State)
	}
	if node, _ := cluster.GetNode("node-1"); node.State != "drained" {
		t.Fatalf("node-1 State = %q, want drained", node.State)
	}
}

func TestCoreIMEXBreakfixLoop(t *testing.T) {
	cluster := NewClusterState("node-1")
	if err := cluster.InjectScenario("node-1", coreIMEXBreakfixScenario()); err != nil {
		t.Fatalf("InjectScenario failed: %v", err)
	}

	node, _ := cluster.GetNode("node-1")
	if node.State != "imex_reset" {
		t.Fatalf("initial State = %q, want imex_reset", node.State)
	}
	if node.SlurmState != SlurmDrained {
		t.Fatalf("initial SlurmState = %q, want drained", node.SlurmState)
	}
	if !node.Reservations["oos_triage_breakfix"] {
		t.Fatal("node should start in breakfix reservation")
	}

	// A breakfix script restarts the service over SSH, as
	// ssh.bash(hostname, "sudo systemctl restart nvidia-imex") does.
	result, err := cluster.ApplySSHCommand("node-1", "sudo systemctl restart nvidia-imex")
	if err != nil {
		t.Fatalf("restart imex failed: %v", err)
	}
	if !result.Matched || !result.Succeeded || result.To != "standard_validation" {
		t.Fatalf("restart result = %+v, want successful transition to standard_validation", result)
	}

	node, _ = cluster.GetNode("node-1")
	if node.HasFault("service.nvidia_imex.wedged") {
		t.Fatal("IMEX fault should be cleared after service restart")
	}
	if node.IsCheckFailing("hw_drv_gpu_imex_topo") {
		t.Fatal("IMEX healthcheck should be cleared after service restart")
	}
	if node.Attempts["imex_restart"] != 1 {
		t.Fatalf("imex_restart attempts = %d, want 1", node.Attempts["imex_restart"])
	}

	// The script then validates the repair with a healthcheck.
	result, err = cluster.ApplySSHCommand("node-1", "sudo /cm/shared/healthcheck/healthcheck.py -v --no-slurm")
	if err != nil {
		t.Fatalf("healthcheck failed: %v", err)
	}
	if !result.Matched || !result.Succeeded || result.To != "send_to_production" {
		t.Fatalf("healthcheck result = %+v, want successful transition to send_to_production", result)
	}

	node, _ = cluster.GetNode("node-1")
	if node.Attempts["healthcheck"] != 1 {
		t.Fatalf("healthcheck attempts = %d, want 1", node.Attempts["healthcheck"])
	}

	// The script returns the node through the Slurm module rather than direct SSH.
	result, err = cluster.ApplyEvent(Event{
		Kind:    ActionSlurmResume,
		NodeID:  "node-1",
		Command: `slurm.set_slurm_state("node-1", "RESUME")`,
	})
	if err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	if !result.Matched || !result.Succeeded || result.To != "returned_to_production" {
		t.Fatalf("resume result = %+v, want successful transition to returned_to_production", result)
	}

	node, _ = cluster.GetNode("node-1")
	if node.ScenarioID != "" {
		t.Fatalf("ScenarioID = %q, want cleared scenario", node.ScenarioID)
	}
	if node.State != "" {
		t.Fatalf("final State = %q, want cleared scenario state", node.State)
	}
	if node.SlurmState != SlurmIdle {
		t.Fatalf("final SlurmState = %q, want idle", node.SlurmState)
	}
	if node.DrainReason != "" {
		t.Fatalf("DrainReason = %q, want cleared", node.DrainReason)
	}
	if node.Reservations["oos_triage_breakfix"] {
		t.Fatal("node should be removed from breakfix reservation")
	}
	if len(node.Faults) != 0 {
		t.Fatalf("Faults = %v, want none", node.Faults)
	}
	if len(node.FailingChecks) != 0 {
		t.Fatalf("FailingChecks = %v, want none", node.FailingChecks)
	}
}
