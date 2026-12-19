// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"strings"
	"testing"
	"time"

	coreV1 "k8s.io/api/core/v1"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

func nodeReadsPod(namespace, name, node string, phase coreV1.PodPhase, statuses ...coreV1.ContainerStatus) *coreV1.Pod {
	containers := make([]coreV1.Container, 0, len(statuses))
	for _, status := range statuses {
		containers = append(containers, coreV1.Container{Name: status.Name})
	}
	return &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       coreV1.PodSpec{NodeName: node, Containers: containers},
		Status:     coreV1.PodStatus{Phase: phase, ContainerStatuses: statuses},
	}
}

func nodeReadsActivities(objects ...*coreV1.Pod) (*Activities, *fake.Clientset) {
	clientset := fake.NewClientset()
	for _, pod := range objects {
		_ = clientset.Tracker().Add(pod)
	}
	return &Activities{
		allowedClusterNames: newAllowedClusterNames([]string{"alpha"}),
		clientsetFactory: func(string) (kubernetes.Interface, error) {
			return clientset, nil
		},
	}, clientset
}

func TestNodeReadsPodStateInWords(t *testing.T) {
	running := coreV1.ContainerStatus{Name: "app", Ready: true, State: coreV1.ContainerState{Running: &coreV1.ContainerStateRunning{}}}
	crashing := coreV1.ContainerStatus{
		Name:         "worker",
		RestartCount: 7,
		State:        coreV1.ContainerState{Waiting: &coreV1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: coreV1.ContainerState{Terminated: &coreV1.ContainerStateTerminated{
			Reason: "Error", ExitCode: 1, FinishedAt: metaV1.NewTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		}},
	}
	pulling := coreV1.ContainerStatus{Name: "app", State: coreV1.ContainerState{Waiting: &coreV1.ContainerStateWaiting{Reason: "ImagePullBackOff"}}}
	done := coreV1.ContainerStatus{Name: "job", State: coreV1.ContainerState{Terminated: &coreV1.ContainerStateTerminated{Reason: "Completed"}}}
	notReady := coreV1.ContainerStatus{Name: "app", State: coreV1.ContainerState{Running: &coreV1.ContainerStateRunning{}}}

	withInit := nodeReadsPod("default", "with-init", "worker-1", coreV1.PodRunning, running)
	withInit.Status.InitContainerStatuses = []coreV1.ContainerStatus{{Name: "setup", State: coreV1.ContainerState{Terminated: &coreV1.ContainerStateTerminated{Reason: "Completed"}}}}
	owned := nodeReadsPod("kube-system", "kube-proxy-abcde", "worker-1", coreV1.PodRunning, running)
	owned.OwnerReferences = []metaV1.OwnerReference{{Kind: "DaemonSet", Name: "kube-proxy"}}
	leaving := nodeReadsPod("default", "leaving", "worker-1", coreV1.PodRunning, running)
	deleted := metaV1.NewTime(time.Now())
	leaving.DeletionTimestamp = &deleted

	tests := []struct {
		name        string
		pod         *coreV1.Pod
		wantHealthy bool
		wantState   string
		wantReady   string
		wantLast    string
		wantOwner   string
	}{
		{name: "running and ready", pod: nodeReadsPod("default", "ok", "worker-1", coreV1.PodRunning, running), wantHealthy: true, wantState: "running", wantReady: "1/1"},
		{name: "restarting", pod: nodeReadsPod("default", "crash", "worker-1", coreV1.PodRunning, crashing), wantState: "worker waiting: CrashLoopBackOff", wantReady: "0/1", wantLast: "worker ended: Error (exit code 1) at 2026-01-02T03:04:05Z"},
		{name: "image cannot be pulled", pod: nodeReadsPod("default", "pull", "worker-1", coreV1.PodPending, pulling), wantState: "app waiting: ImagePullBackOff", wantReady: "0/1"},
		{name: "completed job", pod: nodeReadsPod("default", "job", "worker-1", coreV1.PodSucceeded, done), wantHealthy: true, wantState: "completed", wantReady: "0/1"},
		{name: "running but not ready", pod: nodeReadsPod("default", "slow", "worker-1", coreV1.PodRunning, notReady), wantState: "app running, not ready", wantReady: "0/1"},
		{name: "a completed init container is not a fault", pod: withInit, wantHealthy: true, wantState: "running", wantReady: "1/1"},
		{name: "owner", pod: owned, wantHealthy: true, wantState: "running", wantReady: "1/1", wantOwner: "DaemonSet/kube-proxy"},
		{name: "being deleted", pod: leaving, wantState: "terminating", wantReady: "1/1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := nodePodFromPod(tc.pod)
			if got.Healthy != tc.wantHealthy || got.State != tc.wantState || got.Ready != tc.wantReady || got.LastState != tc.wantLast || got.Owner != tc.wantOwner {
				t.Fatalf("got healthy=%v state=%q ready=%q last=%q owner=%q", got.Healthy, got.State, got.Ready, got.LastState, got.Owner)
			}
		})
	}
	if got := nodePodFromPod(nodeReadsPod("default", "crash", "worker-1", coreV1.PodRunning, crashing)); got.Restarts != 7 {
		t.Fatalf("restarts = %d, want 7", got.Restarts)
	}
}

func TestNodeReadsListNodeWorkload(t *testing.T) {
	running := coreV1.ContainerStatus{Name: "app", Ready: true, State: coreV1.ContainerState{Running: &coreV1.ContainerStateRunning{}}}
	failing := coreV1.ContainerStatus{Name: "app", State: coreV1.ContainerState{Waiting: &coreV1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
	a, _ := nodeReadsActivities(
		nodeReadsPod("team-a", "web", "worker-1", coreV1.PodRunning, running),
		nodeReadsPod("team-b", "batch", "worker-1", coreV1.PodRunning, failing),
		nodeReadsPod("kube-system", "proxy", "worker-1", coreV1.PodRunning, running),
		nodeReadsPod("team-a", "elsewhere", "worker-2", coreV1.PodRunning, failing),
	)

	got, err := a.listNodeWorkload(context.Background(), listNodeWorkloadArgs{ClusterName: "alpha", NodeName: "worker-1", Limit: 100})
	if err != nil {
		t.Fatalf("listNodeWorkload: %v", err)
	}
	names := make([]string, 0, len(got.Pods))
	for _, pod := range got.Pods {
		names = append(names, pod.Namespace+"/"+pod.Name)
	}
	// Only this node's pods, the unhealthy one first, the rest by namespace and name.
	if want := "team-b/batch kube-system/proxy team-a/web"; strings.Join(names, " ") != want {
		t.Fatalf("pods = %v, want %s", names, want)
	}

	for _, args := range []listNodeWorkloadArgs{
		{ClusterName: "alpha", NodeName: "", Limit: 10},
		{ClusterName: "alpha", NodeName: "Not A Name", Limit: 10},
		{ClusterName: "alpha", NodeName: "worker-1", Limit: 0},
		{ClusterName: "alpha", NodeName: "worker-1", Limit: nodeReadMaxPods + 1},
	} {
		if _, err := a.listNodeWorkload(context.Background(), args); err == nil {
			t.Fatalf("args %+v: expected an error", args)
		}
	}
	if _, err := a.listNodeWorkload(context.Background(), listNodeWorkloadArgs{ClusterName: "beta", NodeName: "worker-1", Limit: 10}); err == nil {
		t.Fatal("a cluster outside the allowed ones must be refused")
	}
}

func TestNodeReadsObjectEvents(t *testing.T) {
	running := coreV1.ContainerStatus{Name: "app", Ready: true, State: coreV1.ContainerState{Running: &coreV1.ContainerStateRunning{}}}
	a, clientset := nodeReadsActivities(
		nodeReadsPod("team-a", "web", "worker-1", coreV1.PodRunning, running),
		nodeReadsPod("team-a", "elsewhere", "worker-2", coreV1.PodRunning, running),
	)
	at := func(minute int) metaV1.Time { return metaV1.NewTime(time.Date(2026, 1, 2, 3, minute, 0, 0, time.UTC)) }
	event := func(namespace, name, kind, object, reason, message string, last metaV1.Time, count int32) *coreV1.Event {
		return &coreV1.Event{
			ObjectMeta:     metaV1.ObjectMeta{Name: name, Namespace: namespace},
			InvolvedObject: coreV1.ObjectReference{Kind: kind, Name: object, Namespace: namespace},
			Type:           coreV1.EventTypeWarning,
			Reason:         reason,
			Message:        message,
			LastTimestamp:  last,
			Count:          count,
			Source:         coreV1.EventSource{Component: "kubelet"},
		}
	}
	for _, e := range []*coreV1.Event{
		event("default", "n1", "Node", "worker-1", "NodeNotReady", "Node worker-1 status is now: NodeNotReady", at(10), 1),
		event("default", "n2", "Node", "worker-1", "NodeReady", "Node worker-1 status is now: NodeReady", at(30), 1),
		event("kube-system", "n3", "Node", "worker-1", "Rebooted", strings.Repeat("long ", 200), at(20), 3),
		event("default", "other-node", "Node", "worker-2", "NodeReady", "another node", at(40), 1),
		event("team-a", "p1", "Pod", "web", "BackOff", "Back-off restarting failed container", at(15), 12),
		event("team-a", "p2", "Pod", "elsewhere", "BackOff", "another pod", at(16), 2),
	} {
		_ = clientset.Tracker().Add(e)
	}

	got, err := a.readObjectEvents(context.Background(), readObjectEventsArgs{ClusterName: "alpha", Kind: "Node", Name: "worker-1", Limit: 10})
	if err != nil {
		t.Fatalf("node events: %v", err)
	}
	reasons := make([]string, 0, len(got.Events))
	for _, e := range got.Events {
		reasons = append(reasons, e.Reason)
	}
	// Across namespaces, this node only, newest first.
	if want := "NodeReady Rebooted NodeNotReady"; strings.Join(reasons, " ") != want || got.Truncated {
		t.Fatalf("reasons = %v truncated = %v, want %s", reasons, got.Truncated, want)
	}
	if message := got.Events[1].Message; !strings.HasSuffix(message, " ...") || len([]rune(message)) > nodeReadMessageChars+4 || got.Events[1].Count != 3 {
		t.Fatalf("message not shortened or count wrong: %d runes, count %d", len([]rune(message)), got.Events[1].Count)
	}

	limited, err := a.readObjectEvents(context.Background(), readObjectEventsArgs{ClusterName: "alpha", Kind: "Node", Name: "worker-1", Limit: 2})
	if err != nil || len(limited.Events) != 2 || !limited.Truncated {
		t.Fatalf("limit 2: err=%v events=%d truncated=%v", err, len(limited.Events), limited.Truncated)
	}

	pod, err := a.readObjectEvents(context.Background(), readObjectEventsArgs{ClusterName: "alpha", Kind: "Pod", Namespace: "team-a", Name: "web", OnNode: "worker-1", Limit: 10})
	if err != nil || len(pod.Events) != 1 || pod.Events[0].Reason != "BackOff" || pod.Events[0].Source != "kubelet" {
		t.Fatalf("pod events: err=%v events=%+v", err, pod.Events)
	}

	// The node binding: a pod scheduled elsewhere is refused, not read.
	if _, err := a.readObjectEvents(context.Background(), readObjectEventsArgs{ClusterName: "alpha", Kind: "Pod", Namespace: "team-a", Name: "elsewhere", OnNode: "worker-1", Limit: 10}); err == nil || !strings.Contains(err.Error(), "not scheduled on node worker-1") {
		t.Fatalf("a pod of another node must be refused, got %v", err)
	}
	for _, args := range []readObjectEventsArgs{
		{ClusterName: "alpha", Kind: "Secret", Name: "x", Limit: 5},
		{ClusterName: "alpha", Kind: "Node", Name: "", Limit: 5},
		{ClusterName: "alpha", Kind: "Node", Name: "worker-1", Limit: nodeReadMaxEvents + 1},
		{ClusterName: "alpha", Kind: "Pod", Namespace: "", Name: "web", Limit: 5},
		{ClusterName: "alpha", Kind: "Pod", Namespace: "team-a", Name: "missing", Limit: 5},
	} {
		if _, err := a.readObjectEvents(context.Background(), args); err == nil {
			t.Fatalf("args %+v: expected an error", args)
		}
	}
}

func TestNodeReadsPodLogTail(t *testing.T) {
	running := coreV1.ContainerStatus{Name: "app", Ready: true, State: coreV1.ContainerState{Running: &coreV1.ContainerStateRunning{}}}
	sidecar := coreV1.ContainerStatus{Name: "sidecar", RestartCount: 4, State: coreV1.ContainerState{Waiting: &coreV1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}
	a, _ := nodeReadsActivities(
		nodeReadsPod("team-a", "web", "worker-1", coreV1.PodRunning, running, sidecar),
		nodeReadsPod("team-a", "elsewhere", "worker-2", coreV1.PodRunning, running),
	)

	// With no container named, the one at fault is taken.
	got, err := a.readPodLogTail(context.Background(), readPodLogTailArgs{ClusterName: "alpha", Namespace: "team-a", PodName: "web", OnNode: "worker-1", TailLines: 20, MaxBytes: 1000})
	if err != nil {
		t.Fatalf("readPodLogTail: %v", err)
	}
	if got.Container != "sidecar" || got.Text == "" || got.Truncated {
		t.Fatalf("got container=%q text=%q truncated=%v", got.Container, got.Text, got.Truncated)
	}

	// The byte limit keeps the end of the text and says that the start was cut.
	cut, err := a.readPodLogTail(context.Background(), readPodLogTailArgs{ClusterName: "alpha", Namespace: "team-a", PodName: "web", Container: "app", TailLines: 20, MaxBytes: 4})
	if err != nil || !cut.Truncated || len(cut.Text) != 4 || cut.Container != "app" {
		t.Fatalf("byte limit: err=%v text=%q truncated=%v", err, cut.Text, cut.Truncated)
	}

	if _, err := a.readPodLogTail(context.Background(), readPodLogTailArgs{ClusterName: "alpha", Namespace: "team-a", PodName: "elsewhere", OnNode: "worker-1", TailLines: 20, MaxBytes: 1000}); err == nil || !strings.Contains(err.Error(), "not scheduled on node worker-1") {
		t.Fatalf("a pod of another node must be refused, got %v", err)
	}
	for _, args := range []readPodLogTailArgs{
		{ClusterName: "alpha", Namespace: "team-a", PodName: "web", Container: "nope", TailLines: 20, MaxBytes: 1000},
		{ClusterName: "alpha", Namespace: "team-a", PodName: "web", TailLines: 0, MaxBytes: 1000},
		{ClusterName: "alpha", Namespace: "team-a", PodName: "web", TailLines: nodeReadMaxLines + 1, MaxBytes: 1000},
		{ClusterName: "alpha", Namespace: "team-a", PodName: "web", TailLines: 20, MaxBytes: nodeReadMaxLogSize + 1},
		{ClusterName: "alpha", Namespace: "team-a", PodName: "missing", TailLines: 20, MaxBytes: 1000},
	} {
		if _, err := a.readPodLogTail(context.Background(), args); err == nil {
			t.Fatalf("args %+v: expected an error", args)
		}
	}
}
