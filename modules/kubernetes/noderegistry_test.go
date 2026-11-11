// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"net/netip"
	"reflect"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func TestKubernetesNodeToDatacenterNode(t *testing.T) {
	t.Parallel()

	node := &Node{
		UID:           "uid-123",
		Name:          "kwok-node-0",
		Cluster:       "kwok-cluster-0",
		InternalIP:    netip.MustParseAddr("10.0.0.1"),
		Unschedulable: true,
		DomainLabel:   "domain-a",
		ProviderID:    "cloud://region/instance-123",
	}

	dcNode := kubernetesNodeToDatacenterNode(node)

	if dcNode.DatacenterNodeID != "uid-123" {
		t.Fatalf("DatacenterNodeID = %q, want uid-123", dcNode.DatacenterNodeID)
	}
	if dcNode.Hostname != "kwok-node-0" {
		t.Fatalf("Hostname = %q, want kwok-node-0", dcNode.Hostname)
	}
	if dcNode.ClusterID != "kwok-cluster-0" {
		t.Fatalf("ClusterID = %q, want kwok-cluster-0", dcNode.ClusterID)
	}
	if dcNode.IP != node.InternalIP {
		t.Fatalf("IP = %v, want %v", dcNode.IP, node.InternalIP)
	}
	if len(dcNode.Tags) != 2 {
		t.Fatalf("len(Tags) = %d, want 2", len(dcNode.Tags))
	}

	k8sID := dcNode.Identifiers["kubernetes"]
	if k8sID == nil {
		t.Fatal("expected kubernetes identifier to be pre-populated")
	}
	if k8sID.SystemNodeID != "kwok-node-0" {
		t.Fatalf("kubernetes SystemNodeID = %q, want kwok-node-0", k8sID.SystemNodeID)
	}
	providerID := dcNode.Identifiers["kubernetes_provider_id"]
	if providerID == nil || providerID.DatacenterNodeID != node.UID || providerID.SystemName != "kubernetes_provider_id" || providerID.SystemNodeID != node.ProviderID {
		t.Fatalf("provider identifier = %+v, want the unmodified provider ID for node UID %q", providerID, node.UID)
	}
}

func TestKubernetesNodeToDatacenterNodeWithoutIP(t *testing.T) {
	t.Parallel()

	node := &Node{
		UID:     "uid-456",
		Name:    "kwok-node-1",
		Cluster: "kwok-cluster-0",
	}

	dcNode := kubernetesNodeToDatacenterNode(node)
	if dcNode.IP.IsValid() {
		t.Fatalf("expected empty IP, got %v", dcNode.IP)
	}
	if _, ok := dcNode.Identifiers["kubernetes_provider_id"]; ok {
		t.Fatal("empty provider ID must not produce a registry identifier")
	}
}

func TestKubernetesNodeProviderIDDoesNotReplaceNodeIdentity(t *testing.T) {
	t.Parallel()
	first := kubernetesNodeToDatacenterNode(&Node{UID: "uid-first", Name: "node-first", ProviderID: "cloud://instance-123"})
	second := kubernetesNodeToDatacenterNode(&Node{UID: "uid-second", Name: "node-second", ProviderID: "cloud://instance-123"})
	if first.DatacenterNodeID == second.DatacenterNodeID {
		t.Fatal("nodes with different UIDs must remain distinct even when provider IDs match")
	}
	for _, node := range []*noderegistry.DatacenterNode{first, second} {
		if got := node.Identifiers["kubernetes_provider_id"]; got == nil || got.DatacenterNodeID != node.DatacenterNodeID || got.SystemNodeID != "cloud://instance-123" {
			t.Fatalf("provider identifier for node %q = %+v", node.DatacenterNodeID, got)
		}
	}
}

func TestCollectNodeInventoryFiltersConfiguredClusterNames(t *testing.T) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	mod := &Module{
		config: &ModuleConfig{ClusterNames: []string{"beta"}},
		getClustersFromConfigFn: temporalutil.NewExecuteActivityFunc[getClustersFromConfigArgs, getClustersFromConfigResult](
			"kubernetes",
			"get_clusters_from_config",
			nil,
			temporalutil.DefaultFastTimeout,
		),
		listNodesFn: temporalutil.NewExecuteActivityFunc[listNodesArgs, listNodesResult](
			"kubernetes",
			"list_nodes",
			nil,
			temporalutil.DefaultFastTimeout,
		),
	}
	listedClusters := []string{}

	env.RegisterActivityWithOptions(
		func(context.Context, getClustersFromConfigArgs) (*getClustersFromConfigResult, error) {
			return &getClustersFromConfigResult{Clusters: []string{"alpha", "beta"}}, nil
		},
		activity.RegisterOptions{Name: "kubernetes/get_clusters_from_config"},
	)
	env.RegisterActivityWithOptions(
		func(_ context.Context, args listNodesArgs) (*listNodesResult, error) {
			listedClusters = append(listedClusters, args.ClusterName)
			return &listNodesResult{
				Nodes: []*Node{
					{
						UID:     "uid-beta",
						Name:    "node-beta",
						Cluster: args.ClusterName,
					},
				},
			}, nil
		},
		activity.RegisterOptions{Name: "kubernetes/list_nodes"},
	)

	wf := func(ctx workflow.Context) ([]string, error) {
		nodes, err := mod.CollectNodeInventory(ctx)
		if err != nil {
			return nil, err
		}
		clusterIDs := make([]string, 0, len(nodes))
		for _, node := range nodes {
			clusterIDs = append(clusterIDs, node.ClusterID)
		}
		return clusterIDs, nil
	}
	env.RegisterWorkflow(wf)
	env.ExecuteWorkflow(wf)

	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	var got []string
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("GetWorkflowResult() error = %v", err)
	}
	if want := []string{"beta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("cluster IDs = %v, want %v", got, want)
	}
	if want := []string{"beta"}; !reflect.DeepEqual(listedClusters, want) {
		t.Fatalf("listed clusters = %v, want %v", listedClusters, want)
	}
}
