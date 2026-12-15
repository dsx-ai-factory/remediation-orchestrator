// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestPhaseResetHostnames(t *testing.T) {
	got, err := phaseResetHostnames("node[01,03-04],node01,Node01")
	if err != nil || !slices.Equal(got, []string{"Node01", "node01", "node03", "node04"}) {
		t.Fatal(got, err)
	}
	if got, err = phaseResetHostnames("n[0001-8000]"); err != nil || len(got) != 8000 {
		t.Fatal(len(got), err)
	}
	for _, raw := range []string{"", ",n", "n,", "n, ,m", "n[1,,2]", "n[,1]", "n[1,]", "n[]", "n[1-", "n[3-1]", "n[0001-8001]", "n[0001-8000],n0001"} {
		if _, err = phaseResetHostnames(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestPhaseResetSelection(t *testing.T) {
	var locations []topology.NodeLocation
	for i := 1; i <= 24; i++ {
		d := "domain01"
		if i >= 9 && i <= 16 {
			d = "domain02"
		}
		locations = append(locations, topology.NodeLocation{NodeName: fmt.Sprintf("node%02d", i), RackName: fmt.Sprintf("rack%d", (i-1)/4), DomainName: d})
	}
	locations = append(locations, locations[0], topology.NodeLocation{NodeName: "fake001", DomainName: "domain01"})
	hierarchy, err := topology.NewHierarchy(locations)
	if err != nil {
		t.Fatal(err)
	}
	provider := &mockTopologyProvider{hierarchy: hierarchy}
	registry := newMockNodeRegistryProvider().
		AddNodeWithSync("", "node01", "old", noderegistry.SyncStatusStale).
		AddNode("", "node01", "current").
		AddNodeWithSync("", "node02", "stale-only", noderegistry.SyncStatusStale).
		AddNode("", "node03", "a").AddNode("", "node03", "b").
		AddNode("", "node04", "four").AddNode("", "node09", "nine").
		AddNode("", "node05", "four").AddNode("", "outside", "outside")
	registry.nodes["/node03/b"].UpdatedAt = time.Now()
	m := &Module{topologyProvider: provider, nodeRegistryProvider: registry}
	lookup := (&screentestActivities{module: m}).phaseResetDomains
	m.phaseResetDomainsFn = temporalutil.RegisterActivity(worker.NewMockWorker(), "screentest", "phase_reset_domains", lookup, temporalutil.DefaultFastTimeout)
	for _, tc := range []struct{ raw, reason string }{
		{"node[01-04],node09,node01", ""},
		{"node01,node07", "node07"},
		{"node01,outside", "outside"},
		{"node04,node05", "four"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(lookup, activity.RegisterOptions{Name: "screentest/phase_reset_domains"})
			var targets []pipeline.PhaseResetTarget
			var domains []pipeline.PhaseResetDomain
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				var resolveErr error
				targets, domains, resolveErr = m.phaseResetSelection(ctx, tc.raw)
				return resolveErr
			})
			workflowErr := env.GetWorkflowError()
			if tc.reason != "" {
				if workflowErr == nil || !strings.Contains(workflowErr.Error(), tc.reason) || len(targets) != 0 {
					t.Fatalf("targets = %+v, err = %v", targets, workflowErr)
				}
				return
			}
			want := []pipeline.PhaseResetDomain{{Name: "domain01", Selected: 4, Total: 16}, {Name: "domain02", Selected: 1, Total: 8}}
			if workflowErr != nil || provider.hierarchyCalls != 1 || len(targets) != 5 || !slices.Equal(domains, want) {
				t.Fatal(targets, domains, workflowErr)
			}
			if targets[0].DatacenterNodeID != "current" || targets[1].DatacenterNodeID != "stale-only" || targets[2].DatacenterNodeID != "b" || targets[4].Domain != "domain02" {
				t.Fatal(targets)
			}
		})
	}
}
