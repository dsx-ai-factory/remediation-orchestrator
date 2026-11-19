// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func TestDiagnosticStarlarkBindings(t *testing.T) {
	t.Parallel()
	var podArgs getPodArgs
	var podsArgs []listPodResourcesArgs
	var eventsArgs listEventsArgs
	var daemonSetsArgs listDaemonSetsArgs
	var logReads []readPodLogsArgs
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(_ context.Context, args getPodArgs) (*getPodResult, error) {
		podArgs = args
		return &getPodResult{Object: map[string]any{"metadata": map[string]any{"uid": "pod-1"}}}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/get_pod"})
	env.RegisterActivityWithOptions(func(_ context.Context, args listPodResourcesArgs) (*diagnosticPage, error) {
		podsArgs = append(podsArgs, args)
		return &diagnosticPage{Items: []map[string]any{{"spec": map[string]any{"nodeName": "worker-1"}}}, ContinueToken: "next", ResourceVersion: "42"}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/list_pod_resources"})
	env.RegisterActivityWithOptions(func(_ context.Context, args listEventsArgs) (*diagnosticPage, error) {
		eventsArgs = args
		return &diagnosticPage{Items: []map[string]any{{"message": "details"}}}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/list_events"})
	env.RegisterActivityWithOptions(func(_ context.Context, args listDaemonSetsArgs) (*diagnosticPage, error) {
		daemonSetsArgs = args
		return &diagnosticPage{Items: []map[string]any{{"spec": map[string]any{"template": "full-template"}}}}, nil
	}, activity.RegisterOptions{Name: ModuleName + "/list_daemonsets"})
	env.RegisterActivityWithOptions(func(_ context.Context, args readPodLogsArgs) (*scriptrt.File, error) {
		logReads = append(logReads, args)
		return scriptrt.NewFile("pod-logs.txt", podLogFileSourceName, "metadata-only"), nil
	}, activity.RegisterOptions{Name: ModuleName + "/prepare_pod_logs"})
	module := &Module{
		config:             &ModuleConfig{ClusterNames: []string{"test"}},
		getPodFn:           temporalutil.NewExecuteActivityFunc[getPodArgs, getPodResult](ModuleName, "get_pod", nil, temporalutil.DefaultFastTimeout),
		listPodResourcesFn: temporalutil.NewExecuteActivityFunc[listPodResourcesArgs, diagnosticPage](ModuleName, "list_pod_resources", nil, temporalutil.DefaultFastTimeout),
		listEventsFn:       temporalutil.NewExecuteActivityFunc[listEventsArgs, diagnosticPage](ModuleName, "list_events", nil, temporalutil.DefaultFastTimeout),
		listDaemonSetsFn:   temporalutil.NewExecuteActivityFunc[listDaemonSetsArgs, diagnosticPage](ModuleName, "list_daemonsets", nil, temporalutil.DefaultFastTimeout),
		preparePodLogsFn:   temporalutil.NewExecuteActivityFunc[readPodLogsArgs, scriptrt.File](ModuleName, "prepare_pod_logs", nil, temporalutil.DefaultFastTimeout),
	}
	runtime, session := nodeMutationScript(t, module, `
    handle = kubernetes.tenant_pod_handle("default", "worker-pod")
    pod = kubernetes.get_pod(handle)
    if pod["metadata"]["uid"] != "pod-1":
        fail("full Pod missing")
    page = kubernetes.list_pod_resources(namespace="default", node="worker-1", label_selector="app=worker", limit=2, continue_token="prior")
    if page["pods"][0]["spec"]["nodeName"] != "worker-1" or page["continue_token"] != "next" or page["resource_version"] != "42":
        fail("Pod page contract")
    events = kubernetes.list_events(namespace="default", object_name="worker-pod", object_kind="Pod", object_uid="pod-1", limit=3, continue_token="events-next")
    if events["events"][0]["message"] != "details":
        fail("Event page contract")
    daemonsets = kubernetes.list_daemonsets("agents", label_selector="app=agent", limit=4, continue_token="ds-next")
    if daemonsets["daemonsets"][0]["spec"]["template"] != "full-template":
        fail("DaemonSet page contract")
    logs = kubernetes.get_pod_logs(handle, "worker", previous=True, since_time="2026-01-01T00:00:00Z", tail_lines=20, max_bytes=4096, timestamps=False)
    if logs.name != "pod-logs.txt" or logs.file_source != "kubernetes-pod-logs":
        fail("log contract")
    kubernetes.list_pod_resources()
    kubernetes.get_pod_logs(handle, "worker")
`)
	env.ExecuteWorkflow(func(ctx workflow.Context) error { return executeNodeMutationScript(ctx, runtime, session) })
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if podArgs.ClusterName != "test" || podArgs.Namespace != "default" || podArgs.PodName != "worker-pod" {
		t.Fatalf("Pod args %#v", podArgs)
	}
	if len(podsArgs) != 2 || podsArgs[0].NodeName != "worker-1" || podsArgs[0].Namespace != "default" || podsArgs[0].LabelSelector != "app=worker" || podsArgs[0].Limit != 2 || podsArgs[0].ContinueToken != "prior" || podsArgs[1].ClusterName != "test" || podsArgs[1].Limit != defaultResourcePageSize || podsArgs[1].Namespace != "" {
		t.Fatalf("Pod list args %#v", podsArgs)
	}
	if eventsArgs.ClusterName != "test" || eventsArgs.Namespace != "default" || eventsArgs.ObjectName != "worker-pod" || eventsArgs.ObjectKind != "Pod" || eventsArgs.ObjectUID != "pod-1" || eventsArgs.Limit != 3 || eventsArgs.ContinueToken != "events-next" {
		t.Fatalf("Event args %#v", eventsArgs)
	}
	if daemonSetsArgs.ClusterName != "test" || daemonSetsArgs.Namespace != "agents" || daemonSetsArgs.LabelSelector != "app=agent" || daemonSetsArgs.Limit != 4 || daemonSetsArgs.ContinueToken != "ds-next" {
		t.Fatalf("DaemonSet args %#v", daemonSetsArgs)
	}
	if len(logReads) != 2 {
		t.Fatalf("log calls %#v", logReads)
	}
	logs := logReads[0]
	if logs.ClusterName != "test" || logs.PodName != "worker-pod" || logs.Namespace != "default" || logs.Container != "worker" || !logs.Previous || logs.SinceTime != "2026-01-01T00:00:00Z" || logs.TailLines != 20 || logs.MaxBytes != 4096 || logs.Timestamps {
		t.Fatalf("log args %#v", logs)
	}
	if logReads[1].MaxBytes != defaultPodLogBytes || logReads[1].Previous || logReads[1].TailLines != 0 || logReads[1].SinceTime != "" || !logReads[1].Timestamps {
		t.Fatalf("default log args %#v", logReads[1])
	}
}
