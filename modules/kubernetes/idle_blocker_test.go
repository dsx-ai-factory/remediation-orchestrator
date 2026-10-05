// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	coreV1 "k8s.io/api/core/v1"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

func TestIdleBlockerPodName(t *testing.T) {
	t.Parallel()

	got := idleBlockerPodName("worker-1")
	want := "maestro-idle-blocker-worker-1"
	if got != want {
		t.Fatalf("idleBlockerPodName() = %q, want %q", got, want)
	}

	longNode := strings.Repeat("a", 80)
	longName := idleBlockerPodName(longNode)
	if len(longName) > maxKubernetesDNSLabelSize {
		t.Fatalf("idleBlockerPodName() length = %d, want <= %d", len(longName), maxKubernetesDNSLabelSize)
	}
	if !strings.HasPrefix(longName, idleBlockerPodPrefix) {
		t.Fatalf("idleBlockerPodName() = %q, want prefix %q", longName, idleBlockerPodPrefix)
	}
}

func TestNewIdleBlockerPod_MinimalResourcesAndLabels(t *testing.T) {
	t.Parallel()

	pod := newIdleBlockerPod("maestro-idle-blocker-node-1", "maestro", "node-1", defaultIdleBlockerImage)

	if pod.Spec.NodeName != "node-1" {
		t.Fatalf("NodeName = %q, want node-1", pod.Spec.NodeName)
	}
	if pod.Labels[idleBlockerLabelKey] != idleBlockerLabelValue {
		t.Fatalf("idle-blocker label = %q, want %q", pod.Labels[idleBlockerLabelKey], idleBlockerLabelValue)
	}
	if len(pod.Spec.Containers) != 1 {
		t.Fatalf("len(Containers) = %d, want 1", len(pod.Spec.Containers))
	}
	container := pod.Spec.Containers[0]
	if container.Image != defaultIdleBlockerImage {
		t.Fatalf("Image = %q, want %q", container.Image, defaultIdleBlockerImage)
	}
	if container.Resources.Requests.Cpu().MilliValue() != 1 {
		t.Fatalf("CPU request = %d, want 1m", container.Resources.Requests.Cpu().MilliValue())
	}
}

func TestCreateIdleBlockerPod_Idempotent(t *testing.T) {
	t.Parallel()

	nodeName := "worker-1"
	podName := idleBlockerPodName(nodeName)
	existing := &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      podName,
			Namespace: "default",
			Labels: map[string]string{
				idleBlockerLabelKey: idleBlockerLabelValue,
			},
		},
		Spec: coreV1.PodSpec{NodeName: nodeName},
		Status: coreV1.PodStatus{
			Phase: coreV1.PodRunning,
		},
	}

	clientset := fake.NewSimpleClientset(idleBlockerTestNode(nodeName, "uid-worker-1"), existing)
	a := newIdleBlockerTestActivities(t, clientset)

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.createIdleBlockerPod)

	val, err := env.ExecuteActivity(a.createIdleBlockerPod, createIdleBlockerPodArgs{
		ClusterName: "test-cluster",
		Namespace:   "default",
		NodeName:    nodeName,
	})
	if err != nil {
		t.Fatalf("createIdleBlockerPod() error = %v", err)
	}
	var result createIdleBlockerPodResult
	if err := val.Get(&result); err != nil {
		t.Fatalf("decode createIdleBlockerPod result: %v", err)
	}
	if result.PodName != podName {
		t.Fatalf("PodName = %q, want %q", result.PodName, podName)
	}

	createCalls := 0
	for _, action := range clientset.Actions() {
		if action.GetVerb() == "create" && action.GetResource().Resource == "pods" {
			createCalls++
		}
	}
	if createCalls != 0 {
		t.Fatalf("create calls = %d, want 0 for idempotent create", createCalls)
	}
}

func TestDeleteIdleBlockerPod_ErrorsWhenNoIntent(t *testing.T) {
	t.Parallel()

	clientset := fake.NewSimpleClientset(idleBlockerTestNode("worker-1", "uid-worker-1"))
	a := newIdleBlockerTestActivities(t, clientset)

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.deleteIdleBlockerPod)

	_, err := env.ExecuteActivity(a.deleteIdleBlockerPod, deleteIdleBlockerPodArgs{
		ClusterName:     "test-cluster",
		Namespace:       "default",
		NodeName:        "worker-1",
		WaitForDeletion: false,
	})
	if err == nil {
		t.Fatal("deleteIdleBlockerPod() error = nil, want no intent row error")
	}
}

func TestDeleteIdleBlockerPod_NoOpWhenPodAbsent(t *testing.T) {
	t.Parallel()

	nodeName := "worker-1"
	nodeUID := "uid-worker-1"
	clientset := fake.NewSimpleClientset(idleBlockerTestNode(nodeName, nodeUID))
	a := newIdleBlockerTestActivities(t, clientset)
	ctx := idleBlockerTestContext(t)

	if err := a.upsertActiveIdleBlockerIntent(ctx, "test-cluster", testNodeInstance(nodeName, nodeUID), "default", defaultIdleBlockerImage); err != nil {
		t.Fatalf("upsertActiveIdleBlockerIntent() error = %v", err)
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.deleteIdleBlockerPod)

	_, err := env.ExecuteActivity(a.deleteIdleBlockerPod, deleteIdleBlockerPodArgs{
		ClusterName:     "test-cluster",
		Namespace:       "default",
		NodeName:        nodeName,
		WaitForDeletion: false,
	})
	if err != nil {
		t.Fatalf("deleteIdleBlockerPod() error = %v", err)
	}

	releasedAt, err := a.getIdleBlockerIntentReleasedAtForTest(ctx, "test-cluster", nodeUID)
	if err != nil {
		t.Fatalf("getIdleBlockerIntentReleasedAtForTest() error = %v", err)
	}
	if releasedAt == nil {
		t.Fatal("released_at = nil, want timestamp after delete")
	}
}

func TestListIdleBlockerPods_FiltersByNode(t *testing.T) {
	t.Parallel()

	blocker := &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      idleBlockerPodName("worker-1"),
			Namespace: "default",
			Labels: map[string]string{
				idleBlockerLabelKey: idleBlockerLabelValue,
			},
		},
		Spec: coreV1.PodSpec{NodeName: "worker-1"},
	}
	otherNode := &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      idleBlockerPodName("worker-2"),
			Namespace: "default",
			Labels: map[string]string{
				idleBlockerLabelKey: idleBlockerLabelValue,
			},
		},
		Spec: coreV1.PodSpec{NodeName: "worker-2"},
	}

	clientset := fake.NewSimpleClientset(blocker, otherNode)
	a := &Activities{
		idleBlockerEnabled: true,
		clientsetFactory: func(_ string) (kubernetes.Interface, error) {
			return clientset, nil
		},
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.listIdleBlockerPods)

	val, err := env.ExecuteActivity(a.listIdleBlockerPods, listIdleBlockerPodsArgs{
		ClusterName: "test-cluster",
		Namespace:   "default",
		NodeName:    "worker-1",
	})
	if err != nil {
		t.Fatalf("listIdleBlockerPods() error = %v", err)
	}
	var result listIdleBlockerPodsResult
	if err := val.Get(&result); err != nil {
		t.Fatalf("decode listIdleBlockerPods result: %v", err)
	}
	if len(result.Pods) != 1 {
		t.Fatalf("len(Pods) = %d, want 1", len(result.Pods))
	}
	if result.Pods[0].Name != blocker.Name {
		t.Fatalf("Pods[0].Name = %q, want %q", result.Pods[0].Name, blocker.Name)
	}
}

func TestCreateIdleBlockerPod_RejectsConflictingPod(t *testing.T) {
	t.Parallel()

	nodeName := "worker-1"
	podName := idleBlockerPodName(nodeName)
	existing := &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      podName,
			Namespace: "default",
		},
		Spec: coreV1.PodSpec{NodeName: nodeName},
	}

	clientset := fake.NewSimpleClientset(existing)
	a := &Activities{
		clientsetFactory: func(_ string) (kubernetes.Interface, error) {
			return clientset, nil
		},
	}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(a.ensureIdleBlockerPod)

	_, err := env.ExecuteActivity(a.ensureIdleBlockerPod, createIdleBlockerPodArgs{
		ClusterName: "test-cluster",
		Namespace:   "default",
		NodeName:    nodeName,
	})
	if err == nil {
		t.Fatal("createIdleBlockerPod() error = nil, want conflict error")
	}
}
