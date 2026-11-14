// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

func validationJobFixture() (completeValidationJobArgs, *unstructured.Unstructured, *batchv1.Job) {
	args := completeValidationJobArgs{ClusterName: "cluster-a", RequestName: "validation-1", RequestUID: "request-uid", NodeName: "worker-1", Namespace: "validation", ExpectedJobName: "recorded-job-1", Succeeded: true}
	request := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "nvsentinel.nvidia.com/v1alpha1", "kind": "ValidationRequest",
		"metadata": map[string]any{"name": args.RequestName, "uid": args.RequestUID, "resourceVersion": "10"},
		"spec":     map[string]any{"nodes": []any{map[string]any{"name": args.NodeName}}},
		"status": map[string]any{"phase": "Running", "testGroups": []any{
			map[string]any{"provider": "k8s-job-provider", "tests": []any{"dcgm-diag-test"}, "nodes": []any{args.NodeName}, "phase": "Succeeded"},
			map[string]any{"provider": "nro-job-provider", "tests": []any{"nro-screentest"}, "nodes": []any{args.NodeName}, "phase": "Running", "attempts": []any{map[string]any{"phase": "Running", "objectName": args.ExpectedJobName}}},
		}},
	}}
	suspend, controller := true, true
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: args.ExpectedJobName, Namespace: args.Namespace, UID: types.UID("job-uid"), ResourceVersion: "20", OwnerReferences: []metav1.OwnerReference{{APIVersion: "nvsentinel.nvidia.com/v1alpha1", Kind: "ValidationRequest", Name: args.RequestName, UID: types.UID(args.RequestUID), Controller: &controller}}},
		Spec:       batchv1.JobSpec{Suspend: &suspend, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{NodeName: args.NodeName}}},
		Status:     batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobSuspended, Status: corev1.ConditionTrue, Reason: "JobSuspended"}}},
	}
	return args, request, job
}

func TestCompleteValidationJobTerminalStatus(t *testing.T) {
	for _, succeeded := range []bool{true, false} {
		t.Run(fmt.Sprintf("succeeded=%v", succeeded), func(t *testing.T) {
			args, request, job := validationJobFixture()
			args.Succeeded = succeeded
			client := kubefake.NewSimpleClientset(job)
			dynamicClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), request)
			result, err := completeValidationJobWithClients(t.Context(), client, dynamicClient, args)
			if err != nil {
				t.Fatal(err)
			}
			if result.JobName != args.ExpectedJobName || result.JobUID != "job-uid" {
				t.Fatalf("unexpected result: %+v", result)
			}
			got, err := client.BatchV1().Jobs(args.Namespace).Get(t.Context(), result.JobName, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !*got.Spec.Suspend || got.Status.StartTime == nil || (succeeded && got.Status.CompletionTime == nil) {
				t.Fatalf("invalid terminal Job: %+v", got)
			}
			target, intermediate := batchv1.JobFailed, batchv1.JobFailureTarget
			if succeeded {
				target, intermediate = batchv1.JobComplete, batchv1.JobSuccessCriteriaMet
			}
			conditions := map[batchv1.JobConditionType]corev1.ConditionStatus{}
			for _, c := range got.Status.Conditions {
				conditions[c.Type] = c.Status
			}
			for _, key := range []batchv1.JobConditionType{target, intermediate, batchv1.JobSuspended} {
				if conditions[key] != corev1.ConditionTrue {
					t.Fatalf("missing true condition %s: %+v", key, got.Status.Conditions)
				}
			}
			patches := 0
			for _, a := range client.Actions() {
				if a.GetVerb() == "patch" {
					patches++
				}
			}
			if patches != 1 {
				t.Fatalf("patch count=%d", patches)
			}
			if _, err := completeValidationJobWithClients(t.Context(), client, dynamicClient, args); err != nil {
				t.Fatalf("same result replay: %v", err)
			}
			newPatches := 0
			for _, a := range client.Actions() {
				if a.GetVerb() == "patch" {
					newPatches++
				}
			}
			if newPatches != patches {
				t.Fatal("idempotent replay wrote Job status")
			}
			args.Succeeded = !succeeded
			if _, err := completeValidationJobWithClients(t.Context(), client, dynamicClient, args); err == nil {
				t.Fatal("accepted conflicting result")
			}
			for _, a := range dynamicClient.Actions() {
				if a.GetVerb() != "get" {
					t.Fatalf("modified ValidationRequest: %v", a)
				}
			}
		})
	}
}

func TestCompleteValidationJobRejectsUnsafeInputs(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*completeValidationJobArgs, *unstructured.Unstructured, *batchv1.Job)
	}{
		{"missing request UID", func(a *completeValidationJobArgs, _ *unstructured.Unstructured, _ *batchv1.Job) { a.RequestUID = "" }},
		{"namespace path", func(a *completeValidationJobArgs, _ *unstructured.Unstructured, _ *batchv1.Job) {
			a.Namespace = "validation/other"
		}},
		{"replaced request", func(_ *completeValidationJobArgs, r *unstructured.Unstructured, _ *batchv1.Job) {
			r.SetUID("replacement")
		}},
		{"deleting request", func(_ *completeValidationJobArgs, r *unstructured.Unstructured, _ *batchv1.Job) {
			now := metav1.Now()
			r.SetDeletionTimestamp(&now)
		}},
		{"wrong node", func(a *completeValidationJobArgs, _ *unstructured.Unstructured, _ *batchv1.Job) {
			a.NodeName = "worker-2"
		}},
		{"DCGM pending", func(_ *completeValidationJobArgs, r *unstructured.Unstructured, _ *batchv1.Job) {
			validationFixtureGroups(r)[0].(map[string]any)["phase"] = "Running"
		}},
		{"DCGM failed", func(_ *completeValidationJobArgs, r *unstructured.Unstructured, _ *batchv1.Job) {
			validationFixtureGroups(r)[0].(map[string]any)["phase"] = "Failed"
		}},
		{"ambiguous NRO group", func(_ *completeValidationJobArgs, r *unstructured.Unstructured, _ *batchv1.Job) {
			g := validationFixtureGroups(r)
			r.Object["status"].(map[string]any)["testGroups"] = append(g, g[1])
		}},
		{"other provider", func(_ *completeValidationJobArgs, r *unstructured.Unstructured, _ *batchv1.Job) {
			validationFixtureGroups(r)[1].(map[string]any)["provider"] = "k8s-job-provider"
		}},
		{"batched nodes", func(_ *completeValidationJobArgs, r *unstructured.Unstructured, _ *batchv1.Job) {
			validationFixtureGroups(r)[1].(map[string]any)["nodes"] = []any{"worker-1", "worker-2"}
		}},
		{"stale attempt", func(_ *completeValidationJobArgs, r *unstructured.Unstructured, _ *batchv1.Job) {
			g := validationFixtureGroups(r)[1].(map[string]any)
			g["attempts"] = append(g["attempts"].([]any), map[string]any{"phase": "Running", "objectName": "new-job"})
		}},
		{"missing owner", func(_ *completeValidationJobArgs, _ *unstructured.Unstructured, j *batchv1.Job) {
			j.OwnerReferences = nil
		}},
		{"wrong owner UID", func(_ *completeValidationJobArgs, _ *unstructured.Unstructured, j *batchv1.Job) {
			j.OwnerReferences[0].UID = "other"
		}},
		{"unsuspended", func(_ *completeValidationJobArgs, _ *unstructured.Unstructured, j *batchv1.Job) {
			*j.Spec.Suspend = false
		}},
		{"other pod target", func(_ *completeValidationJobArgs, _ *unstructured.Unstructured, j *batchv1.Job) {
			j.Spec.Template.Spec.NodeName = "worker-2"
		}},
		{"active pods", func(_ *completeValidationJobArgs, _ *unstructured.Unstructured, j *batchv1.Job) { j.Status.Active = 1 }},
		{"already ran pods", func(_ *completeValidationJobArgs, _ *unstructured.Unstructured, j *batchv1.Job) {
			j.Status.Succeeded = 1
		}},
		{"failure target", func(_ *completeValidationJobArgs, _ *unstructured.Unstructured, j *batchv1.Job) {
			j.Status.Conditions = append(j.Status.Conditions, batchv1.JobCondition{Type: batchv1.JobFailureTarget, Status: corev1.ConditionTrue})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, request, job := validationJobFixture()
			tc.mutate(&args, request, job)
			client := kubefake.NewSimpleClientset(job)
			dynamicClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), request)
			if _, err := completeValidationJobWithClients(t.Context(), client, dynamicClient, args); err == nil {
				t.Fatal("unsafe input accepted")
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "patch" || action.GetVerb() == "update" {
					t.Fatal("wrote unsafe Job")
				}
			}
		})
	}
}

func validationFixtureGroups(r *unstructured.Unstructured) []any {
	return r.Object["status"].(map[string]any)["testGroups"].([]any)
}

func TestCompleteValidationJobDetectsUnlabelledPod(t *testing.T) {
	args, request, job := validationJobFixture()
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "unlabelled-pod", Namespace: args.Namespace, OwnerReferences: []metav1.OwnerReference{{UID: job.UID}}}}
	client := kubefake.NewSimpleClientset(job, pod)
	dynamicClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), request)
	if _, err := completeValidationJobWithClients(t.Context(), client, dynamicClient, args); err == nil || !strings.Contains(err.Error(), "has a pod") {
		t.Fatalf("got %v", err)
	}
}

func TestCompleteValidationJobRejectsRequestRace(t *testing.T) {
	args, request, job := validationJobFixture()
	client := kubefake.NewSimpleClientset(job)
	dynamicClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), request)
	reads := 0
	dynamicClient.PrependReactor("get", "validationrequests", func(ktesting.Action) (bool, runtime.Object, error) {
		reads++
		result := request.DeepCopy()
		if reads > 1 {
			result.SetResourceVersion("11")
		}
		return true, result, nil
	})
	if _, err := completeValidationJobWithClients(t.Context(), client, dynamicClient, args); err == nil || !strings.Contains(err.Error(), "changed before") {
		t.Fatalf("got %v", err)
	}
	for _, a := range client.Actions() {
		if a.GetVerb() == "patch" {
			t.Fatal("patched after request changed")
		}
	}
}

func TestCompleteValidationJobUsesConditionalStatusPatch(t *testing.T) {
	args, request, job := validationJobFixture()
	client := kubefake.NewSimpleClientset(job)
	dynamicClient := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), request)
	client.PrependReactor("patch", "jobs", func(a ktesting.Action) (bool, runtime.Object, error) {
		action := a.(ktesting.PatchAction)
		if action.GetSubresource() != "status" || action.GetPatchType() != types.JSONPatchType {
			t.Fatalf("wrong patch: %v", action)
		}
		var ops []struct {
			Op    string `json:"op"`
			Path  string `json:"path"`
			Value any    `json:"value"`
		}
		if err := json.Unmarshal(action.GetPatch(), &ops); err != nil {
			t.Fatal(err)
		}
		if len(ops) != 3 || ops[0].Op != "test" || ops[0].Path != "/metadata/uid" || ops[0].Value != string(job.UID) || ops[1].Op != "test" || ops[1].Path != "/metadata/resourceVersion" || ops[1].Value != job.ResourceVersion || ops[2].Path != "/status" {
			t.Fatalf("unconditional patch: %s", action.GetPatch())
		}
		return true, nil, fmt.Errorf("resource version changed")
	})
	if _, err := completeValidationJobWithClients(t.Context(), client, dynamicClient, args); err == nil || !strings.Contains(err.Error(), "resource version changed") {
		t.Fatalf("got %v", err)
	}
}
