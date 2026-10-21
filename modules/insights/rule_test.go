// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

func TestDetermination_ParseRule(t *testing.T) {
	tc := []string{
		"partition !~ interactive => NOT_GPU",
		"reservation    =~ demo_provider_.+ => CSPU",
		"reason!~[A]=>FAILED",
		"state =~ ALLOCATED|MIXED => FAILED",
	}
	for i := range tc {
		_, err := ParseRule(tc[i])
		if err != nil {
			t.Error(err)
		}
	}
}

func TestDetermination_EvaluateRule(t *testing.T) {
	node := &slurm.Node{
		Partitions:         []string{"interactive", "batch", "backfill"},
		ActiveReservations: []string{"triage_demo"},
		ScontrolState:      []string{"IDLE", "RESERVED"},
		Reason:             "[J] TICKET-911; [A] In automation; node unexpectedly quit",
		NodeID:             "gpu-h100-099",
	}
	tcTrue := []string{
		"partition =~ interactive => GPU",
		"partition =~ ^backfill$ => GPU",
		"partition =~ bat.. => GPU",
		"partition =~ batch|interactive => GPU",
		"partition =~ interactive|batch => GPU",
		"reservation =~ demo$ => FAILED",
		"state =~ IDLE => FAILED",
		`reason =~ \[A\] => FAILED`,
		"hostname =~ gpu => GPU",
		"hostname =~ gpu =>", // Empty determination is allowed
	}
	tcFalse := []string{
		"partition !~ interactive => GPU",
		"partition !~ (interactive|xyz) => GPU",
		"partition =~ batch_long => GPU",
		`reason !~ \[A\] => FAILED`,
		"hostname =~ cpu => NOT_GPU",
		"hostname !~ gpu => NOT_GPU",
		`partition =~ back$ => GPU`,
	}
	for i := range tcTrue {
		r, err := ParseRule(tcTrue[i])
		if err != nil {
			t.Fatalf("failed to parse rule: %v", err)
		}
		actual, ok := r.Evaluate(node)
		if !ok {
			t.Fatalf("expected rule to evaluate true: %s", tcTrue[i])
		}
		p := strings.LastIndex(tcTrue[i], "=>")
		expected := strings.TrimSpace(tcTrue[i][p+2:])
		if expected != actual {
			t.Fatalf("expected determination to be %s, got %s, for: %s", expected, actual, tcTrue[i])
		}
	}
	for i := range tcFalse {
		r, err := ParseRule(tcFalse[i])
		if err != nil {
			t.Error(err)
		}
		_, ok := r.Evaluate(node)
		if ok {
			t.Fatalf("expected rule to evaluate false: %s", tcFalse[i])
		}
	}
}

func TestDetermination_EvaluateRuleset(t *testing.T) {
	node := &slurm.Node{
		Partitions:         []string{"interactive", "batch"},
		ActiveReservations: []string{"triage_demo"},
		ScontrolState:      []string{"IDLE", "RESERVED"},
		Reason:             "[J] TICKET-911; [A] In automation; node unexpectedly quit",
		NodeID:             "gpu-h100-099",
	}

	// First match
	rr, _ := ParseRuleset([]string{
		"partition =~ interactive => GPU",
		"reservation =~ demo => CUSTOM",
	})
	d, _ := rr.Evaluate(node)
	if d != "GPU" {
		t.Fatalf("expected determination GPU, got %s", d)
	}

	// Last match
	rr, _ = ParseRuleset([]string{
		"partition !~ interactive => NOT_GPU",
		"state =~ UNKNOWN|INVALID_REG => FAILED",
		"hostname =~ cpu => EXCLUDED",
		`reason =~ \[A\] => AUTOMATION`,
	})
	d, _ = rr.Evaluate(node)
	if d != "AUTOMATION" {
		t.Fatalf("expected determination AUTOMATION, got %s", d)
	}

	// No match
	rr, _ = ParseRuleset([]string{
		"partition =~ xyz => GPU",
		"reservation =~ xyz => CUSTOM",
	})
	d, _ = rr.Evaluate(node)
	if d != "" {
		t.Fatalf("expected no determination, got %s", d)
	}
}

func TestDetermination_EvaluateEmpty(t *testing.T) {
	node := &slurm.Node{}
	r, err := ParseRule(`reservation !~ ^(triage_demo|triage_other|demo_provider_repair|)$ => EXCLUDED`)
	if err != nil {
		t.Fatal(err)
	}
	d, match := r.Evaluate(node)
	if d != "" || match {
		t.Fail()
	}

	r, err = ParseRule(`reservation =~ ^$ => EXCLUDED`)
	if err != nil {
		t.Fatal(err)
	}
	d, match = r.Evaluate(node)
	if d != "EXCLUDED" || !match {
		t.Fail()
	}

	r, err = ParseRule(`reservation !~ .+ => EXCLUDED`)
	if err != nil {
		t.Fatal(err)
	}
	d, match = r.Evaluate(node)
	if d != "EXCLUDED" || !match {
		t.Fail()
	}
}
