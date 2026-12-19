// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"go.temporal.io/sdk/workflow"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// Bounded reads about one node, returned to the program as values: the pods
// scheduled on it, the events of the node or of one pod, and the end of one
// container's log. The export_* functions hand out lazy Files for bulk
// collection and keep contents out of workflow history on purpose. These are
// the other case: a program that reasons about one node needs a small amount
// of text, so every result here is capped (pods, events, message length, log
// bytes) and the caps cannot be lifted by the caller.

const (
	nodeReadDefaultPods    = 200
	nodeReadMaxPods        = 500
	nodeReadDefaultEvents  = 30
	nodeReadMaxEvents      = 50
	nodeReadEventPage      = 500
	nodeReadMessageChars   = 300
	nodeReadDefaultLines   = int64(40)
	nodeReadMaxLines       = int64(200)
	nodeReadDefaultLogSize = int64(3000)
	nodeReadMaxLogSize     = int64(16000)
	nodeReadLogStreamCap   = int64(256 * 1024)
)

// NodePod is one pod scheduled on a node, with the state of its containers in words.
type NodePod struct {
	Namespace string
	Name      string
	Phase     string
	Ready     string
	Healthy   bool
	Restarts  int
	State     string
	LastState string
	Owner     string
	CreatedAt time.Time
}

func (p *NodePod) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"namespace":  scriptrt.MakeStarValue("Pod namespace.", p.Namespace),
		"name":       scriptrt.MakeStarValue("Pod name.", p.Name),
		"phase":      scriptrt.MakeStarValue("Pod phase (Pending, Running, Succeeded, Failed, Unknown).", p.Phase),
		"ready":      scriptrt.MakeStarValue("Ready containers over all containers, e.g. \"1/2\".", p.Ready),
		"healthy":    scriptrt.MakeStarValue("True when the pod runs with every container ready, or has completed.", p.Healthy),
		"restarts":   scriptrt.MakeStarValue("Container restarts, summed over the pod's containers.", p.Restarts),
		"state":      scriptrt.MakeStarValue("The pod's state in words; for an unhealthy pod, the container at fault and its waiting or termination reason.", p.State),
		"last_state": scriptrt.MakeStarValue("How the most restarted container last ended: reason, exit code and time; empty when nothing restarted.", p.LastState),
		"owner":      scriptrt.MakeStarValue("The owning object as Kind/name, e.g. DaemonSet/kube-proxy; empty for a bare pod.", p.Owner),
		"created_at": scriptrt.MakeStarValue("Pod creation timestamp.", p.CreatedAt),
	}
}

// NodePodList is the Starlark-exposed result of kubernetes.list_node_workload().
type NodePodList struct {
	Node      string
	Pods      []*NodePod
	Truncated bool
}

func (l *NodePodList) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"node":      scriptrt.MakeStarValue("The node the pods are scheduled on.", l.Node),
		"pods":      scriptrt.MakeStarValue("The pods, unhealthy ones first.", l.Pods),
		"truncated": scriptrt.MakeStarValue("True when the node has more pods than the limit allowed.", l.Truncated),
	}
}

// ObjectEvent is one Kubernetes event about a node or a pod.
type ObjectEvent struct {
	Type     string
	Reason   string
	Message  string
	Source   string
	Count    int
	LastSeen time.Time
}

func (e *ObjectEvent) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"type":      scriptrt.MakeStarValue("Normal or Warning.", e.Type),
		"reason":    scriptrt.MakeStarValue("Machine-readable reason, e.g. NodeNotReady or BackOff.", e.Reason),
		"message":   scriptrt.MakeStarValue("The event's message, shortened to a fixed length.", e.Message),
		"source":    scriptrt.MakeStarValue("The component that reported the event.", e.Source),
		"count":     scriptrt.MakeStarValue("How many times the event occurred.", e.Count),
		"last_seen": scriptrt.MakeStarValue("When the event last occurred.", e.LastSeen),
	}
}

// ObjectEventList is the Starlark-exposed result of kubernetes.read_node_events() and read_pod_events().
type ObjectEventList struct {
	Events    []*ObjectEvent
	Truncated bool
}

func (l *ObjectEventList) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"events":    scriptrt.MakeStarValue("The events, newest first.", l.Events),
		"truncated": scriptrt.MakeStarValue("True when older events were left out.", l.Truncated),
	}
}

// PodLogTail is the Starlark-exposed result of kubernetes.read_pod_log_tail().
type PodLogTail struct {
	Container string
	Previous  bool
	Text      string
	Truncated bool
}

func (t *PodLogTail) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"container": scriptrt.MakeStarValue("The container the log is of.", t.Container),
		"previous":  scriptrt.MakeStarValue("True when the log is of the container's previous, terminated instance.", t.Previous),
		"text":      scriptrt.MakeStarValue("The end of the log, with timestamps.", t.Text),
		"truncated": scriptrt.MakeStarValue("True when the selected lines were longer than the byte limit and their start was cut.", t.Truncated),
	}
}

type (
	listNodeWorkloadArgs struct {
		ClusterName string `json:"cluster_name"`
		NodeName    string `json:"node_name"`
		Limit       int    `json:"limit"`
	}
	readObjectEventsArgs struct {
		ClusterName string `json:"cluster_name"`
		Kind        string `json:"kind"`
		Namespace   string `json:"namespace"`
		Name        string `json:"name"`
		OnNode      string `json:"on_node"`
		Limit       int    `json:"limit"`
	}
	readPodLogTailArgs struct {
		ClusterName string `json:"cluster_name"`
		Namespace   string `json:"namespace"`
		PodName     string `json:"pod_name"`
		Container   string `json:"container"`
		OnNode      string `json:"on_node"`
		Previous    bool   `json:"previous"`
		TailLines   int64  `json:"tail_lines"`
		MaxBytes    int64  `json:"max_bytes"`
	}
)

func validNodeReadName(name string) bool {
	return name != "" && len(validation.IsDNS1123Subdomain(name)) == 0
}

// containerStateWords says what a container is doing and whether that is a problem.
func containerStateWords(status corev1.ContainerStatus) (string, bool) {
	switch {
	case status.State.Waiting != nil:
		reason := status.State.Waiting.Reason
		if reason == "" {
			reason = "no reason given"
		}
		return "waiting: " + reason, true
	case status.State.Terminated != nil:
		terminated := status.State.Terminated
		reason := terminated.Reason
		if reason == "" {
			reason = "no reason given"
		}
		return fmt.Sprintf("terminated: %s (exit code %d)", reason, terminated.ExitCode), terminated.ExitCode != 0
	case status.State.Running != nil:
		if status.Ready {
			return "running", false
		}
		return "running, not ready", true
	}
	return "no state reported", true
}

func nodePodFromPod(pod *corev1.Pod) *NodePod {
	out := &NodePod{
		Namespace: pod.Namespace,
		Name:      pod.Name,
		Phase:     string(pod.Status.Phase),
		CreatedAt: pod.CreationTimestamp.Time,
	}
	if len(pod.OwnerReferences) > 0 {
		out.Owner = pod.OwnerReferences[0].Kind + "/" + pod.OwnerReferences[0].Name
	}

	ready := 0
	for _, status := range pod.Status.ContainerStatuses {
		if status.Ready {
			ready++
		}
	}
	out.Ready = fmt.Sprintf("%d/%d", ready, len(pod.Spec.Containers))

	fault := ""
	mostRestarts := int32(0)
	// Init containers first: one that is stuck explains why the others never started.
	for index, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, status := range statuses {
			out.Restarts += int(status.RestartCount)
			words, bad := containerStateWords(status)
			// A completed init container, and any container of a completed pod, ended as intended.
			if bad && status.State.Running != nil && pod.Status.Phase == corev1.PodSucceeded {
				bad = false
			}
			if index == 0 && status.State.Terminated != nil && status.State.Terminated.ExitCode == 0 {
				bad = false
			}
			if bad && fault == "" {
				fault = status.Name + " " + words
			}
			if last := status.LastTerminationState.Terminated; last != nil && status.RestartCount >= mostRestarts {
				mostRestarts = status.RestartCount
				reason := last.Reason
				if reason == "" {
					reason = "no reason given"
				}
				out.LastState = fmt.Sprintf("%s ended: %s (exit code %d) at %s", status.Name, reason, last.ExitCode, last.FinishedAt.UTC().Format(time.RFC3339))
			}
		}
	}

	switch {
	case pod.DeletionTimestamp != nil:
		out.State = "terminating"
	case pod.Status.Phase == corev1.PodSucceeded:
		out.State = "completed"
		out.Healthy = true
	case fault != "":
		out.State = fault
	case pod.Status.Phase == corev1.PodRunning && ready == len(pod.Spec.Containers):
		out.State = "running"
		out.Healthy = true
	default:
		out.State = strings.ToLower(string(pod.Status.Phase))
	}
	if pod.Status.Reason != "" {
		out.State += " (" + pod.Status.Reason + ")"
	}
	return out
}

// listNodeWorkload lists the pods scheduled on one node across namespaces. One
// page only: a node holds a bounded number of pods, and the caller is told
// when the limit cut the list.
func (a *Activities) listNodeWorkload(ctx context.Context, args listNodeWorkloadArgs) (*NodePodList, error) {
	if !validNodeReadName(args.NodeName) {
		return nil, invalidDiagnosticArgs("a valid node name is required")
	}
	if args.Limit <= 0 || args.Limit > nodeReadMaxPods {
		return nil, invalidDiagnosticArgs(fmt.Sprintf("limit must be between 1 and %d", nodeReadMaxPods))
	}
	client, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get Kubernetes client: %w", err)
	}
	list, err := client.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{
		FieldSelector: fields.OneTermEqualSelector("spec.nodeName", args.NodeName).String(),
		Limit:         int64(args.Limit),
	})
	if err != nil {
		return nil, wrapDiagnosticReadError(err, "couldn't list the pods on node %s", args.NodeName)
	}
	out := &NodePodList{Node: args.NodeName, Pods: make([]*NodePod, 0, len(list.Items)), Truncated: list.Continue != ""}
	for i := range list.Items {
		// A fake or filtering server may ignore the field selector; the node binding must hold regardless.
		if list.Items[i].Spec.NodeName != args.NodeName {
			continue
		}
		out.Pods = append(out.Pods, nodePodFromPod(&list.Items[i]))
	}
	sort.SliceStable(out.Pods, func(i, j int) bool {
		if out.Pods[i].Healthy != out.Pods[j].Healthy {
			return !out.Pods[i].Healthy
		}
		if out.Pods[i].Namespace != out.Pods[j].Namespace {
			return out.Pods[i].Namespace < out.Pods[j].Namespace
		}
		return out.Pods[i].Name < out.Pods[j].Name
	})
	return out, nil
}

// podOnNode gets a pod and, when a node is named, refuses one scheduled elsewhere.
func podOnNode(ctx context.Context, client kubernetes.Interface, namespace, name, node string) (*corev1.Pod, error) {
	if len(validation.IsDNS1123Label(namespace)) != 0 || !validNodeReadName(name) {
		return nil, invalidDiagnosticArgs("a valid namespace and pod name are required")
	}
	pod, err := client.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, wrapDiagnosticReadError(err, "couldn't read pod %s/%s", namespace, name)
	}
	if node != "" && pod.Spec.NodeName != node {
		return nil, invalidDiagnosticArgs(fmt.Sprintf("pod %s/%s is not scheduled on node %s", namespace, name, node))
	}
	return pod, nil
}

func eventLastSeen(event *corev1.Event) time.Time {
	switch {
	case event.Series != nil && !event.Series.LastObservedTime.IsZero():
		return event.Series.LastObservedTime.Time
	case !event.LastTimestamp.IsZero():
		return event.LastTimestamp.Time
	case !event.EventTime.IsZero():
		return event.EventTime.Time
	}
	return event.CreationTimestamp.Time
}

// readObjectEvents reads the events about one node or one pod, newest first.
func (a *Activities) readObjectEvents(ctx context.Context, args readObjectEventsArgs) (*ObjectEventList, error) {
	if args.Kind != "Node" && args.Kind != "Pod" {
		return nil, invalidDiagnosticArgs("kind must be Node or Pod")
	}
	if !validNodeReadName(args.Name) {
		return nil, invalidDiagnosticArgs("a valid object name is required")
	}
	if args.Limit <= 0 || args.Limit > nodeReadMaxEvents {
		return nil, invalidDiagnosticArgs(fmt.Sprintf("limit must be between 1 and %d", nodeReadMaxEvents))
	}
	client, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get Kubernetes client: %w", err)
	}
	// Events about a node are not kept in one namespace, so they are read across all of them.
	namespace := metav1.NamespaceAll
	if args.Kind == "Pod" {
		if _, podErr := podOnNode(ctx, client, args.Namespace, args.Name, args.OnNode); podErr != nil {
			return nil, podErr
		}
		namespace = args.Namespace
	}
	selector := fields.AndSelectors(
		fields.OneTermEqualSelector("involvedObject.kind", args.Kind),
		fields.OneTermEqualSelector("involvedObject.name", args.Name),
	)
	list, err := client.CoreV1().Events(namespace).List(ctx, metav1.ListOptions{FieldSelector: selector.String(), Limit: nodeReadEventPage})
	if err != nil {
		return nil, wrapDiagnosticReadError(err, "couldn't read the events of %s %s", args.Kind, args.Name)
	}
	events := make([]*ObjectEvent, 0, len(list.Items))
	for i := range list.Items {
		event := &list.Items[i]
		if event.InvolvedObject.Kind != args.Kind || event.InvolvedObject.Name != args.Name {
			continue
		}
		count := int(event.Count)
		if event.Series != nil && int(event.Series.Count) > count {
			count = int(event.Series.Count)
		}
		if count == 0 {
			count = 1
		}
		source := event.Source.Component
		if source == "" {
			source = event.ReportingController
		}
		events = append(events, &ObjectEvent{
			Type:     event.Type,
			Reason:   event.Reason,
			Message:  shortenText(event.Message, nodeReadMessageChars),
			Source:   source,
			Count:    count,
			LastSeen: eventLastSeen(event),
		})
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].LastSeen.After(events[j].LastSeen) })
	out := &ObjectEventList{Events: events, Truncated: list.Continue != ""}
	if len(events) > args.Limit {
		out.Events = events[:args.Limit]
		out.Truncated = true
	}
	return out, nil
}

func shortenText(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + " ..."
}

// logContainer picks the container whose log explains the most: one that
// restarted or is not ready, else the pod's first.
func logContainer(pod *corev1.Pod) string {
	for _, statuses := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, status := range statuses {
			if _, bad := containerStateWords(status); bad || status.RestartCount > 0 {
				return status.Name
			}
		}
	}
	if len(pod.Spec.Containers) > 0 {
		return pod.Spec.Containers[0].Name
	}
	return ""
}

func podHasContainer(pod *corev1.Pod, name string) bool {
	for _, container := range pod.Spec.InitContainers {
		if container.Name == name {
			return true
		}
	}
	for _, container := range pod.Spec.Containers {
		if container.Name == name {
			return true
		}
	}
	for _, container := range pod.Spec.EphemeralContainers {
		if container.Name == name {
			return true
		}
	}
	return false
}

// readPodLogTail reads the last lines of one container's log, capped in lines and bytes.
func (a *Activities) readPodLogTail(ctx context.Context, args readPodLogTailArgs) (*PodLogTail, error) {
	if args.TailLines <= 0 || args.TailLines > nodeReadMaxLines {
		return nil, invalidDiagnosticArgs(fmt.Sprintf("tail_lines must be between 1 and %d", nodeReadMaxLines))
	}
	if args.MaxBytes <= 0 || args.MaxBytes > nodeReadMaxLogSize {
		return nil, invalidDiagnosticArgs(fmt.Sprintf("max_bytes must be between 1 and %d", nodeReadMaxLogSize))
	}
	client, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get Kubernetes client: %w", err)
	}
	pod, err := podOnNode(ctx, client, args.Namespace, args.PodName, args.OnNode)
	if err != nil {
		return nil, err
	}
	container := args.Container
	if container == "" {
		container = logContainer(pod)
	}
	if container == "" || !podHasContainer(pod, container) {
		return nil, invalidDiagnosticArgs(fmt.Sprintf("pod %s/%s has no container named %q", args.Namespace, args.PodName, container))
	}
	tail := args.TailLines
	stream, err := client.CoreV1().Pods(args.Namespace).GetLogs(args.PodName, &corev1.PodLogOptions{
		Container:  container,
		Previous:   args.Previous,
		TailLines:  &tail,
		Timestamps: true,
	}).Stream(ctx)
	if err != nil {
		return nil, wrapDiagnosticReadError(err, "couldn't read the log of %s/%s container %s", args.Namespace, args.PodName, container)
	}
	defer func() { _ = stream.Close() }()
	// The line limit bounds the count, not the length of a line: read a capped amount and keep its end.
	data, err := io.ReadAll(io.LimitReader(stream, nodeReadLogStreamCap))
	if err != nil {
		return nil, fmt.Errorf("couldn't read the log stream of %s/%s: %w", args.Namespace, args.PodName, err)
	}
	out := &PodLogTail{Container: container, Previous: args.Previous}
	if int64(len(data)) > args.MaxBytes {
		data = data[int64(len(data))-args.MaxBytes:]
		out.Truncated = true
	}
	out.Text = strings.ToValidUTF8(string(data), "?")
	return out, nil
}

func (m *Module) addNodeReadFunctions(members scriptrt.StarDict) {
	members["list_node_workload"] = scriptrt.MakeStarFn(
		"List the pods scheduled on one node, across namespaces, with the state of their containers in words: ready count, restarts, the waiting or termination reason of a container at fault, and how the most restarted container last ended. Unhealthy pods come first. The cluster is the tenant's single configured cluster. A bounded read for a program that reasons about one node: it returns values, where export_pods returns a File for bulk collection. Requires list on pods in all namespaces.",
		[]scriptrt.Param{
			{Name: "node", Doc: "The node whose pods to list."},
			{Name: "limit", Doc: "Maximum number of pods to return, at most 500. Defaults to 200.", Optional: true, Default: nodeReadDefaultPods},
		},
		[]scriptrt.Return{{Name: "pods", Doc: "NodePodList with the node, the pods and whether the limit cut the list."}},
		func(ctx workflow.Context, node string, limit int) (*NodePodList, error) {
			cluster, err := m.tenantClusterName(ctx)
			if err != nil {
				return nil, err
			}
			return m.listNodeWorkloadFn(ctx, listNodeWorkloadArgs{ClusterName: cluster, NodeName: node, Limit: limit}).Get(ctx)
		},
	)
	members["read_node_events"] = scriptrt.MakeStarFn(
		"Read the Kubernetes events about one node, newest first: type, reason, a shortened message, the reporting component, the count and when it last occurred. The cluster is the tenant's single configured cluster. Bounded in number and message length; export_events returns the complete list as a File. Requires list on events in all namespaces.",
		[]scriptrt.Param{
			{Name: "node", Doc: "The node whose events to read."},
			{Name: "limit", Doc: "Maximum number of events to return, at most 50. Defaults to 30.", Optional: true, Default: nodeReadDefaultEvents},
		},
		[]scriptrt.Return{{Name: "events", Doc: "ObjectEventList with the events and whether older ones were left out."}},
		func(ctx workflow.Context, node string, limit int) (*ObjectEventList, error) {
			cluster, err := m.tenantClusterName(ctx)
			if err != nil {
				return nil, err
			}
			return m.readObjectEventsFn(ctx, readObjectEventsArgs{ClusterName: cluster, Kind: "Node", Name: node, Limit: limit}).Get(ctx)
		},
	)
	members["read_pod_events"] = scriptrt.MakeStarFn(
		"Read the Kubernetes events about one pod, newest first, with the same fields and bounds as read_node_events. The cluster is the tenant's single configured cluster. With on_node set, a pod that is not scheduled on that node is refused, so a program that works on one node cannot be led to another node's pods. Requires get on pods and list on events.",
		[]scriptrt.Param{
			{Name: "namespace", Doc: "The pod's namespace."},
			{Name: "pod", Doc: "The pod's name."},
			{Name: "on_node", Doc: "Refuse the read unless the pod is scheduled on this node. Empty: no such check.", Optional: true, Default: ""},
			{Name: "limit", Doc: "Maximum number of events to return, at most 50. Defaults to 30.", Optional: true, Default: nodeReadDefaultEvents},
		},
		[]scriptrt.Return{{Name: "events", Doc: "ObjectEventList with the events and whether older ones were left out."}},
		func(ctx workflow.Context, namespace, pod, onNode string, limit int) (*ObjectEventList, error) {
			cluster, err := m.tenantClusterName(ctx)
			if err != nil {
				return nil, err
			}
			return m.readObjectEventsFn(ctx, readObjectEventsArgs{ClusterName: cluster, Kind: "Pod", Namespace: namespace, Name: pod, OnNode: onNode, Limit: limit}).Get(ctx)
		},
	)
	members["read_pod_log_tail"] = scriptrt.MakeStarFn(
		"Read the last lines of one container's log as text, with timestamps. The cluster is the tenant's single configured cluster. Bounded: at most 200 lines and 16000 bytes; when the lines are longer than max_bytes their start is cut and truncated is True. With no container named, the one that restarted or is not ready is taken, else the pod's first. With on_node set, a pod that is not scheduled on that node is refused. The text enters workflow history and has no content redaction: get_pod_logs returns a File instead and is the function for collecting logs. Requires get on pods and pods/log.",
		[]scriptrt.Param{
			{Name: "namespace", Doc: "The pod's namespace."},
			{Name: "pod", Doc: "The pod's name."},
			{Name: "container", Doc: "Regular, init or ephemeral container name. Empty: the container that restarted or is not ready, else the first.", Optional: true, Default: ""},
			{Name: "previous", Doc: "Read the previous, terminated instance of the container: what a restarting container wrote before it ended. Default false.", Optional: true, Default: false},
			{Name: "tail_lines", Doc: "How many lines from the end, at most 200. Defaults to 40.", Optional: true, Default: nodeReadDefaultLines},
			{Name: "max_bytes", Doc: "Byte limit of the returned text, at most 16000. Defaults to 3000.", Optional: true, Default: nodeReadDefaultLogSize},
			{Name: "on_node", Doc: "Refuse the read unless the pod is scheduled on this node. Empty: no such check.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "log", Doc: "PodLogTail with the container, whether it is the previous instance, the text and whether it was cut."}},
		func(ctx workflow.Context, namespace, pod, container string, previous bool, tailLines, maxBytes int64, onNode string) (*PodLogTail, error) {
			cluster, err := m.tenantClusterName(ctx)
			if err != nil {
				return nil, err
			}
			return m.readPodLogTailFn(ctx, readPodLogTailArgs{ClusterName: cluster, Namespace: namespace, PodName: pod, Container: container, OnNode: onNode, Previous: previous, TailLines: tailLines, MaxBytes: maxBytes}).Get(ctx)
		},
	)
}
