// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"errors"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// testKubeClassifier classifies a kubernetes spec's nodes with screening the
// one testing role
func testKubeClassifier(api *fakeKubernetesAPI, locations locationReader) *kubeClassifier {
	return newKubeClassifier(newKubePopulation(api), locations, kubeBoundBindings().platform.(kubernetesBindings), map[string]bool{"screening": true})
}

// classifyKube also checks the classifier wrote nothing: hand-in is the
// operator's job
func classifyKube(t *testing.T, node kubernetes.NodeDetail, locations *fakeLocations, unit groupingUnit) NodeClassification {
	t.Helper()
	api := &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{node}}
	got, err := testKubeClassifier(api, locations).ClassifyNodes(nil, []string{node.Name}, unit)
	if err != nil || len(got) != 1 {
		t.Fatalf("ClassifyNodes = %v, %v, want one classification", got, err)
	}
	if len(api.calls) != 0 {
		t.Errorf("calls = %v, want none", api.methods())
	}
	return got[0]
}

func placedN1() *fakeLocations {
	return &fakeLocations{locations: map[string]topology.NodeLocation{"n1": {DomainName: "dom1", RackName: "rack1"}}}
}

// placedAll places every node of api in dom1
func placedAll(api *fakeKubernetesAPI) *fakeLocations {
	locations := &fakeLocations{locations: map[string]topology.NodeLocation{}}
	for _, node := range api.nodes {
		locations.locations[node.Name] = topology.NodeLocation{DomainName: "dom1"}
	}
	return locations
}

func TestKubeClassifiesEveryReason(t *testing.T) {
	t.Parallel()
	with := func(base kubernetes.NodeDetail, mutate func(*kubernetes.NodeDetail)) kubernetes.NodeDetail {
		mutate(&base)
		return base
	}
	fenced := func(mutate func(*kubernetes.NodeDetail)) kubernetes.NodeDetail {
		return with(kubeNode("n1", "screening"), mutate)
	}
	handedIn := func(mutate func(*kubernetes.NodeDetail)) kubernetes.NodeDetail {
		return with(labelOnlyNode("n1", "screening"), mutate)
	}
	tests := []struct {
		name   string
		node   kubernetes.NodeDetail
		class  Launchability
		state  string
		reason string
	}{
		{"fenced", kubeNode("n1", "screening"), Launchable, kubeStateReady, ""},
		{"a tolerated taint is not foreign under any effect", fenced(func(n *kubernetes.NodeDetail) {
			n.Taints = append(n.Taints, &kubernetes.Taint{Key: "example.com/validator", Effect: kubeTaintNoExecute})
		}), Launchable, kubeStateReady, ""},
		{"an untolerated gpu taint is foreign", fenced(func(n *kubernetes.NodeDetail) {
			n.Taints = append(n.Taints, &kubernetes.Taint{Key: "nvidia.com/gpu", Effect: kubeTaintNoSchedule})
		}), NonLaunchable, kubeStateForeignTaint, "tainted by another owner: nvidia.com/gpu:NoSchedule"},
		{"our fence on a node in a role of ours is not foreign", kubeNode("n1", "quarantine"), Launchable, kubeStateReady, ""},
		{
			"another pipeline's fence is foreign", kubeNode("n1", "someone-else"), NonLaunchable, kubeStateForeignTaint,
			"tainted by another owner: example.com/fence:NoSchedule",
		},
		{"a cordon is foreign even in a role of ours", fenced(func(n *kubernetes.NodeDetail) {
			n.Taints = append(n.Taints, &kubernetes.Taint{Key: "node.kubernetes.io/unschedulable", Effect: kubeTaintNoSchedule})
		}), NonLaunchable, kubeStateForeignTaint, "tainted by another owner: node.kubernetes.io/unschedulable:NoSchedule"},
		{"an unfenced unlabelled node is judged by its health", kubeNode("n1", ""), Launchable, kubeStateReady, ""},
		{"prefer-no-schedule taint is not a fence", fenced(func(n *kubernetes.NodeDetail) {
			n.Taints = append(n.Taints, &kubernetes.Taint{Key: "other", Effect: "PreferNoSchedule"})
		}), Launchable, kubeStateReady, ""},
		{"not ready", fenced(func(n *kubernetes.NodeDetail) { n.Ready, n.ReadyReason = "False", "KubeletNotReady" }), NonLaunchable, kubeStateNotReady, "not Ready (KubeletNotReady)"},
		{"unknown ready is not ready", fenced(func(n *kubernetes.NodeDetail) { n.Ready = "Unknown" }), NonLaunchable, kubeStateNotReady, "not Ready"},
		{"no ready condition is not ready", fenced(func(n *kubernetes.NodeDetail) { n.Ready = "" }), NonLaunchable, kubeStateNotReady, "not Ready"},
		{"no gpu", fenced(func(n *kubernetes.NodeDetail) { n.GPUCapacity, n.GPUAllocatable = 0, 0 }), NonLaunchable, kubeStateNoGPU, "no nvidia.com/gpu capacity"},
		{"not ready before no gpu", fenced(func(n *kubernetes.NodeDetail) { n.Ready, n.GPUCapacity, n.GPUAllocatable = "False", 0, 0 }), NonLaunchable, kubeStateNotReady, "not Ready"},
		{"no gpu before a foreign taint", fenced(func(n *kubernetes.NodeDetail) {
			n.GPUCapacity, n.GPUAllocatable = 0, 0
			n.Taints = append(n.Taints, &kubernetes.Taint{Key: "maint", Effect: kubeTaintNoSchedule})
		}), NonLaunchable, kubeStateNoGPU, "no nvidia.com/gpu capacity"},
		{"unhealthy gpu", fenced(func(n *kubernetes.NodeDetail) { n.GPUAllocatable = 7 }), NonLaunchable, kubeStateGPUUnhealthy, "7 of 8 GPUs"},
		{"foreign no-schedule taint", fenced(func(n *kubernetes.NodeDetail) {
			n.Taints = append(n.Taints, &kubernetes.Taint{Key: "maint", Value: "x", Effect: kubeTaintNoSchedule})
		}), NonLaunchable, kubeStateForeignTaint, "tainted by another owner: maint:NoSchedule"},
		{"foreign no-execute taint", fenced(func(n *kubernetes.NodeDetail) {
			n.Taints = append(n.Taints, &kubernetes.Taint{Key: "maint", Effect: kubeTaintNoExecute})
		}), NonLaunchable, kubeStateForeignTaint, "maint:NoExecute"},
		{"not ready before an unhealthy gpu", fenced(func(n *kubernetes.NodeDetail) { n.Ready, n.GPUAllocatable = "False", 7 }), NonLaunchable, kubeStateNotReady, "not Ready"},
		{"an unhealthy gpu before a foreign taint", fenced(func(n *kubernetes.NodeDetail) {
			n.GPUAllocatable = 7
			n.Taints = append(n.Taints, &kubernetes.Taint{Key: "maint", Effect: kubeTaintNoSchedule})
		}), NonLaunchable, kubeStateGPUUnhealthy, "7 of 8 GPUs"},
		{"missing taint", labelOnlyNode("n1", "screening"), NonLaunchable, kubeStateUnfenced, "without taint example.com/fence;"},
		{"a fence under any effect counts", handedIn(func(n *kubernetes.NodeDetail) {
			n.Taints = []*kubernetes.Taint{{Key: testKubeFenceKey, Effect: kubeTaintNoExecute}}
		}), Launchable, kubeStateReady, ""},
		{"a non-testing role need not be fenced", labelOnlyNode("n1", "quarantine"), Launchable, kubeStateReady, ""},
		{"a foreign taint before a missing fence", handedIn(func(n *kubernetes.NodeDetail) {
			n.Taints = []*kubernetes.Taint{{Key: "maint", Effect: kubeTaintNoSchedule}}
		}), NonLaunchable, kubeStateForeignTaint, "maint:NoSchedule"},
		{
			"a stale fence on an unlabelled node is foreign", staleFenceNode("n1"), NonLaunchable, kubeStateForeignTaint,
			"tainted by another owner: example.com/fence:NoSchedule",
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := classifyKube(t, tc.node, placedN1(), groupingUnitDomain)
			if got.Launchability != tc.class || got.PlatformState != tc.state || got.Group != "dom1" || got.Rack != "rack1" {
				t.Errorf("classification = %+v, want %s (%s) in dom1", got, tc.class, tc.state)
			}
			if !strings.Contains(got.Reason, tc.reason) || (tc.reason == "") != (got.Reason == "") {
				t.Errorf("reason = %q, want %q", got.Reason, tc.reason)
			}
			wantCode := pipeline.ReasonCodeType("")
			if tc.class == NonLaunchable {
				wantCode = pipeline.ReasonCodeNodeNotEligible
			}
			if got.ReasonCode != wantCode {
				t.Errorf("reason code = %q, want %q", got.ReasonCode, wantCode)
			}
		})
	}
}

func TestKubeClassifierBlanksTheGroupItCannotPlace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		locations *fakeLocations
		unit      groupingUnit
		want      string
	}{
		{"no location", &fakeLocations{}, groupingUnitDomain, "no inventory location"},
		{"no rack", &fakeLocations{locations: map[string]topology.NodeLocation{"n1": {DomainName: "dom1"}}}, groupingUnitRack, "no rack"},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := classifyKube(t, kubeNode("n1", "screening"), tc.locations, tc.unit)
			if got.Launchability != NonLaunchable || got.Group != "" || !strings.Contains(got.Reason, tc.want) {
				t.Errorf("classification = %+v, want non-launchable, blank group, reason %q", got, tc.want)
			}
		})
	}
}

func TestKubeClassifierAnswersEveryHostnameInOrder(t *testing.T) {
	t.Parallel()
	api := &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{kubeNode("n1", "screening"), kubeNode("n2", "screening")}}
	locations := &fakeLocations{locations: map[string]topology.NodeLocation{"n1": {DomainName: "d"}, "n2": {DomainName: "d"}}}
	classifier := testKubeClassifier(api, locations)
	got, err := classifier.ClassifyNodes(nil, []string{"n2", "gone", "n1"}, groupingUnitNode)
	if err != nil || len(got) != 3 {
		t.Fatalf("ClassifyNodes = %v, %v", got, err)
	}
	if got[0].Hostname != "n2" || got[0].Launchability != Launchable || got[2].Hostname != "n1" || got[2].Launchability != Launchable {
		t.Errorf("classifications = %+v, want request order", got)
	}
	if got[1].Launchability != NonLaunchable || got[1].Group != "" || got[1].Reason == "" {
		t.Errorf("gone = %+v, want non-launchable with a blank group", got[1])
	}
	if _, err := classifier.ClassifyNodes(nil, []string{"n1"}, groupingUnitDomain); err != nil {
		t.Fatalf("ClassifyNodes: %v", err)
	}
	if len(locations.asked) != 1 || api.lists != 1 {
		t.Errorf("location reads = %v, lists = %v, want one of each per tick", locations.asked, api.lists)
	}
}

func TestKubeClassifierRefusals(t *testing.T) {
	t.Parallel()
	api := &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{kubeNode("n1", "screening")}}
	if _, err := testKubeClassifier(api, placedN1()).ClassifyNodes(nil, []string{"n1"}, groupingUnit("cluster")); err == nil {
		t.Error("an unknown grouping unit was classified")
	}
	_, err := testKubeClassifier(api, &fakeLocations{err: errors.New("provider down")}).ClassifyNodes(nil, []string{"n1"}, groupingUnitDomain)
	if err == nil || !strings.Contains(err.Error(), "provider down") {
		t.Errorf("error = %v, want the location read's failure", err)
	}
}

// discovery only reads: across a population of every hand-in shape and a
// stale fence, ClassifyNodes makes no write and lists once
func TestKubeClassifierNeverWrites(t *testing.T) {
	t.Parallel()
	api := &fakeKubernetesAPI{nodes: []kubernetes.NodeDetail{
		labelOnlyNode("n1", "screening"), staleFenceNode("n2"), kubeNode("n3", "screening"), labelOnlyNode("n4", "quarantine"),
	}}
	classifier := testKubeClassifier(api, placedAll(api))
	for round := 0; round < 2; round++ {
		got, err := classifier.ClassifyNodes(nil, []string{"n1", "n2", "n3", "n4"}, groupingUnitNode)
		if err != nil || len(got) != 4 {
			t.Fatalf("ClassifyNodes = %v, %v", got, err)
		}
		for i, want := range []string{kubeStateUnfenced, kubeStateForeignTaint, kubeStateReady, kubeStateReady} {
			if got[i].PlatformState != want {
				t.Errorf("round %d: %s = %+v, want %s", round, got[i].Hostname, got[i], want)
			}
		}
	}
	if len(api.calls) != 0 || api.lists != 1 {
		t.Errorf("calls = %v, lists = %d, want no write and one read", api.methods(), api.lists)
	}
}
