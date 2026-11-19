// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

var validationRequestGVR = schema.GroupVersionResource{Group: "nvsentinel.nvidia.com", Version: "v1alpha1", Resource: "validationrequests"}

type completeValidationJobArgs struct {
	ClusterName     string `json:"cluster_name"`
	RequestName     string `json:"request_name"`
	RequestUID      string `json:"request_uid"`
	NodeName        string `json:"node_name"`
	Namespace       string `json:"namespace"`
	ExpectedJobName string `json:"expected_job_name"`
	Succeeded       bool   `json:"succeeded"`
}

type completeValidationJobResult struct {
	JobName string `json:"job_name"`
	JobUID  string `json:"job_uid"`
}

type validationAttempt struct {
	ObjectName string `json:"objectName"`
	Phase      string `json:"phase"`
}

type validationGroup struct {
	Provider string              `json:"provider"`
	Tests    []string            `json:"tests"`
	Nodes    []string            `json:"nodes"`
	Phase    string              `json:"phase"`
	Attempts []validationAttempt `json:"attempts"`
}

func (a *Activities) completeValidationJob(ctx context.Context, args completeValidationJobArgs) (*completeValidationJobResult, error) {
	if err := validateCompleteValidationJobArgs(args); err != nil {
		return nil, err
	}
	client, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, err
	}
	dynamicClient, err := a.DynamicClientForContext(args.ClusterName)
	if err != nil {
		return nil, err
	}
	return completeValidationJobWithClients(ctx, client, dynamicClient, args)
}

func validateCompleteValidationJobArgs(args completeValidationJobArgs) error {
	if args.ClusterName == "" || args.RequestUID == "" || args.ExpectedJobName == "" {
		return fmt.Errorf("cluster, ValidationRequest UID, and expected Job name are required")
	}
	for _, name := range []string{args.RequestName, args.NodeName, args.ExpectedJobName} {
		if errs := validation.IsDNS1123Subdomain(name); len(errs) != 0 {
			return fmt.Errorf("invalid ValidationRequest, node, or Job name %q: %v", name, errs)
		}
	}
	if errs := validation.IsDNS1123Label(args.Namespace); len(errs) != 0 {
		return fmt.Errorf("invalid Job namespace %q: %v", args.Namespace, errs)
	}
	return nil
}

func resolveValidationJob(request *unstructured.Unstructured, args completeValidationJobArgs) (string, bool, error) {
	if request.GetUID() != types.UID(args.RequestUID) || request.GetName() != args.RequestName || request.GetDeletionTimestamp() != nil {
		return "", false, fmt.Errorf("ValidationRequest identity changed or deletion started")
	}
	var body struct {
		Spec struct {
			Nodes []struct {
				Name string `json:"name"`
			} `json:"nodes"`
		} `json:"spec"`
		Status struct {
			Phase      string            `json:"phase"`
			TestGroups []validationGroup `json:"testGroups"`
		} `json:"status"`
	}
	data, err := request.MarshalJSON()
	if err != nil {
		return "", false, err
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return "", false, fmt.Errorf("invalid ValidationRequest: %w", err)
	}
	matches := 0
	for _, node := range body.Spec.Nodes {
		if node.Name == args.NodeName {
			matches++
		}
	}
	if matches != 1 {
		return "", false, fmt.Errorf("ValidationRequest must contain the target node exactly once")
	}
	groups := map[string]validationGroup{}
	for _, group := range body.Status.TestGroups {
		for _, test := range []string{"dcgm-diag-test", "nro-screentest"} {
			if !slices.Contains(group.Tests, test) || !slices.Contains(group.Nodes, args.NodeName) {
				continue
			}
			if _, exists := groups[test]; exists {
				return "", false, fmt.Errorf("ambiguous %s group", test)
			}
			groups[test] = group
		}
	}
	dcgm, ok := groups["dcgm-diag-test"]
	if !ok || dcgm.Phase != "Succeeded" {
		return "", false, fmt.Errorf("target node DCGM validation has not succeeded")
	}
	nro, ok := groups["nro-screentest"]
	if !ok || nro.Provider != "nro-job-provider" || len(nro.Tests) != 1 || len(nro.Nodes) != 1 || len(nro.Attempts) == 0 {
		return "", false, fmt.Errorf("expected one-node NRO Job group with an attempt")
	}
	attempt := nro.Attempts[len(nro.Attempts)-1]
	if attempt.ObjectName != args.ExpectedJobName {
		return "", false, fmt.Errorf("current provider Job does not match the saved attempt")
	}
	terminalPhase := "Failed"
	if args.Succeeded {
		terminalPhase = "Succeeded"
	}
	running := body.Status.Phase == "Running" && nro.Phase == "Running" && attempt.Phase == "Running"
	terminal := (body.Status.Phase == "Running" || body.Status.Phase == terminalPhase) && nro.Phase == terminalPhase && attempt.Phase == terminalPhase
	if !running && !terminal {
		return "", false, fmt.Errorf("ValidationRequest, NRO group, or current attempt is not running or has a conflicting result")
	}
	return attempt.ObjectName, terminal, nil
}

func completeValidationJobWithClients(ctx context.Context, client kubernetes.Interface, dynamicClient dynamic.Interface, args completeValidationJobArgs) (*completeValidationJobResult, error) {
	if err := validateCompleteValidationJobArgs(args); err != nil {
		return nil, err
	}
	requests := dynamicClient.Resource(validationRequestGVR)
	request, err := requests.Get(ctx, args.RequestName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get ValidationRequest: %w", err)
	}
	jobName, requestTerminal, err := resolveValidationJob(request, args)
	if err != nil {
		return nil, err
	}
	jobs := client.BatchV1().Jobs(args.Namespace)
	job, err := jobs.Get(ctx, jobName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get validation Job: %w", err)
	}
	if job.UID == "" || job.ResourceVersion == "" || job.DeletionTimestamp != nil {
		return nil, fmt.Errorf("Job identity changed, resource version is missing, or deletion started")
	}
	owner := metav1.GetControllerOf(job)
	if owner == nil || owner.APIVersion != "nvsentinel.nvidia.com/v1alpha1" || owner.Kind != "ValidationRequest" || owner.Name != args.RequestName || owner.UID != types.UID(args.RequestUID) {
		return nil, fmt.Errorf("Job is not controlled by the expected ValidationRequest")
	}
	if job.Spec.Suspend == nil || !*job.Spec.Suspend || job.Spec.Template.Spec.NodeName != args.NodeName {
		return nil, fmt.Errorf("Job must remain suspended and target the expected node")
	}
	if job.Status.Active != 0 || job.Status.Succeeded != 0 || job.Status.Failed != 0 || (job.Status.Terminating != nil && *job.Status.Terminating != 0) {
		return nil, fmt.Errorf("Job has executed pods")
	}
	// List the namespace to also detect owned pods with missing or altered labels.
	pods, err := client.CoreV1().Pods(args.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list validation Job pods: %w", err)
	}
	for _, pod := range pods.Items {
		for _, ref := range pod.OwnerReferences {
			if ref.UID == job.UID {
				return nil, fmt.Errorf("suspended validation Job has a pod")
			}
		}
	}
	status, alreadyComplete, err := validationJobTerminalStatus(job.Status, args.Succeeded, metav1.NewTime(time.Now().UTC()))
	if err != nil {
		return nil, err
	}
	if requestTerminal && !alreadyComplete {
		return nil, fmt.Errorf("terminal ValidationRequest group has no matching terminal Job")
	}
	result := &completeValidationJobResult{JobName: job.Name, JobUID: string(job.UID)}
	if alreadyComplete {
		return result, nil
	}
	// Kubernetes cannot transact across resources. Re-read the request immediately
	// before the conditional Job patch; any observed request change requires review.
	latest, err := requests.Get(ctx, args.RequestName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("recheck ValidationRequest: %w", err)
	}
	if latest.GetUID() != request.GetUID() || latest.GetResourceVersion() != request.GetResourceVersion() {
		return nil, fmt.Errorf("ValidationRequest changed before Job completion")
	}
	patch, err := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": string(job.UID)},
		{"op": "test", "path": "/metadata/resourceVersion", "value": job.ResourceVersion},
		{"op": "add", "path": "/status", "value": status},
	})
	if err != nil {
		return nil, err
	}
	if _, err := jobs.Patch(ctx, job.Name, types.JSONPatchType, patch, metav1.PatchOptions{}, "status"); err != nil {
		return nil, fmt.Errorf("complete validation Job: %w", err)
	}
	return result, nil
}

func validationJobTerminalStatus(existing batchv1.JobStatus, succeeded bool, now metav1.Time) (batchv1.JobStatus, bool, error) {
	status := *existing.DeepCopy()
	target, intermediate := batchv1.JobFailed, batchv1.JobFailureTarget
	opposite, oppositeIntermediate := batchv1.JobComplete, batchv1.JobSuccessCriteriaMet
	if succeeded {
		target, intermediate, opposite, oppositeIntermediate = batchv1.JobComplete, batchv1.JobSuccessCriteriaMet, batchv1.JobFailed, batchv1.JobFailureTarget
	}
	complete := false
	for _, condition := range status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}
		if condition.Type == opposite || condition.Type == oppositeIntermediate {
			return status, false, fmt.Errorf("Job already has the opposite result")
		}
		if condition.Type == target {
			complete = true
		}
	}
	if complete {
		return status, true, nil
	}
	if status.StartTime == nil {
		status.StartTime = &now
	}
	if succeeded {
		status.CompletionTime = &now
	}
	for _, conditionType := range []batchv1.JobConditionType{intermediate, target} {
		condition := batchv1.JobCondition{Type: conditionType, Status: corev1.ConditionTrue, Reason: "ExternalValidationResult", Message: "External validation completed", LastProbeTime: now, LastTransitionTime: now}
		found := false
		for i := range status.Conditions {
			if status.Conditions[i].Type == conditionType {
				if status.Conditions[i].Status == corev1.ConditionTrue {
					condition = status.Conditions[i]
				}
				status.Conditions[i] = condition
				found = true
				break
			}
		}
		if !found {
			status.Conditions = append(status.Conditions, condition)
		}
	}
	return status, false, nil
}
