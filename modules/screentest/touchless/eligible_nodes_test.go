// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the eligibility adapter: the three-way filter convention
package touchless

import (
	"fmt"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func TestEligibleNodes(t *testing.T) {
	tests := []struct {
		name       string
		stored     string
		wantKind   eligibleScope
		wantNames  []string
		wantListed bool
	}{
		{name: "unset filter means nobody scoped the pipeline", stored: "", wantKind: eligibleNone},
		{name: "an operator-cleared filter reads as unscoped", stored: pipeline.PipelineEligibleNodesFilterNoMatch, wantKind: eligibleNone},
		{name: "star opens the whole population", stored: pipeline.PipelineEligibleNodesFilterAllObserved, wantKind: eligibleAll},
		{name: "a lone name narrows by substring", stored: "node01", wantKind: eligibleNamed, wantNames: []string{"node01"}},
		{name: "a node list narrows by exact names", stored: "node[01-02]", wantKind: eligibleNamed, wantNames: []string{"node01", "node02"}, wantListed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeScreentest{eligibleFilter: tt.stored}
			got, err := newPipelineEligibility(fake, liveScope(t)).EligibleNodes(nil)
			if err != nil {
				t.Fatalf("EligibleNodes: %v", err)
			}
			if got.kind != tt.wantKind || fmt.Sprint(got.names) != fmt.Sprint(tt.wantNames) || got.exactNames != tt.wantListed {
				t.Errorf("scope = %+v, want kind %v names %v listed %v", got, tt.wantKind, tt.wantNames, tt.wantListed)
			}
		})
	}
}

func TestEligibleNodesRefusesAFilterItCannotExpand(t *testing.T) {
	fake := &fakeScreentest{eligibleFilter: "node[01-"}
	if _, err := newPipelineEligibility(fake, liveScope(t)).EligibleNodes(nil); err == nil {
		t.Error("a filter that cannot be expanded was accepted")
	}
}

func TestEligibleNodesPropagatesReadErrors(t *testing.T) {
	fake := &fakeScreentest{eligibleErr: errBoom}
	if _, err := newPipelineEligibility(fake, liveScope(t)).EligibleNodes(nil); err == nil {
		t.Error("a filter read error was swallowed")
	}
}

func TestEligibleNodesRefusesNilResult(t *testing.T) {
	fake := &fakeScreentest{nilResults: true}
	if _, err := newPipelineEligibility(fake, liveScope(t)).EligibleNodes(nil); err == nil {
		t.Error("a nil filter result was accepted; dereferencing it would kill the workflow")
	}
}
