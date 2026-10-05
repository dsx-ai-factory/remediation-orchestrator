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
	"context"
	"errors"
	"fmt"
	"hash/fnv"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	coreV1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

const (
	idleBlockerLabelKey       = "maestro.nvidia.com/idle-blocker"
	idleBlockerLabelValue     = "true"
	defaultIdleBlockerImage   = "registry.k8s.io/pause:3.9"
	idleBlockerPodPrefix      = "maestro-idle-blocker-"
	idleBlockerContainerName  = "idle-blocker"
	maxKubernetesDNSLabelSize = 63

	nonRetryableErrorTypeConflictingIdleBlockerPod = "KubernetesConflictingIdleBlockerPodError"
)

type (
	createIdleBlockerPodArgs struct {
		ClusterName string `json:"cluster_name"`
		Namespace   string `json:"namespace"`
		NodeName    string `json:"node_name"`
		Image       string `json:"image"`
	}
	createIdleBlockerPodResult struct {
		PodName string `json:"pod_name"`
	}

	deleteIdleBlockerPodArgs struct {
		ClusterName     string `json:"cluster_name"`
		Namespace       string `json:"namespace"`
		NodeName        string `json:"node_name"`
		WaitForDeletion bool   `json:"wait_for_deletion"`
	}
	deleteIdleBlockerPodResult struct{}

	listIdleBlockerPodsArgs struct {
		ClusterName string `json:"cluster_name"`
		Namespace   string `json:"namespace"`
		NodeName    string `json:"node_name"`
	}
	listIdleBlockerPodsResult struct {
		Pods []coreV1.Pod `json:"pods"`
	}
)

func idleBlockerPodName(nodeName string) string {
	base := idleBlockerPodPrefix + nodeName
	if len(base) <= maxKubernetesDNSLabelSize {
		return base
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(nodeName))
	suffix := fmt.Sprintf("%x", h.Sum32())
	maxNodeLen := maxKubernetesDNSLabelSize - len(idleBlockerPodPrefix) - len(suffix) - 1
	return idleBlockerPodPrefix + nodeName[:maxNodeLen] + "-" + suffix
}

func newIdleBlockerPod(podName, namespace, nodeName, image string) *coreV1.Pod {
	return &coreV1.Pod{
		ObjectMeta: metaV1.ObjectMeta{
			Name:      podName,
			Namespace: namespace,
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "maestro",
				idleBlockerLabelKey:            idleBlockerLabelValue,
			},
		},
		Spec: coreV1.PodSpec{
			NodeName:      nodeName,
			RestartPolicy: coreV1.RestartPolicyNever,
			Containers: []coreV1.Container{
				{
					Name:  idleBlockerContainerName,
					Image: image,
					Resources: coreV1.ResourceRequirements{
						Requests: coreV1.ResourceList{
							coreV1.ResourceCPU:    *resource.NewMilliQuantity(1, resource.DecimalSI),
							coreV1.ResourceMemory: *resource.NewQuantity(1<<20, resource.BinarySI),
						},
						Limits: coreV1.ResourceList{
							coreV1.ResourceMemory: *resource.NewQuantity(8<<20, resource.BinarySI),
						},
					},
				},
			},
			Tolerations: []coreV1.Toleration{
				{Operator: coreV1.TolerationOpExists},
			},
		},
	}
}

func (a *Activities) createIdleBlockerPod(ctx context.Context, args createIdleBlockerPodArgs) (*createIdleBlockerPodResult, error) {
	if err := a.checkIdleBlockerEnabled(); err != nil {
		return nil, err
	}

	node, err := a.nodeInstanceFromName(ctx, args.ClusterName, args.NodeName)
	if err != nil {
		return nil, err
	}

	image := args.Image
	if image == "" {
		image = defaultIdleBlockerImage
	}
	namespace := args.Namespace
	if namespace == "" {
		namespace = a.idleBlockerNamespaceOrDefault()
	}

	if err := a.upsertActiveIdleBlockerIntent(ctx, args.ClusterName, *node, namespace, image); err != nil {
		return nil, err
	}

	return a.ensureIdleBlockerPod(ctx, createIdleBlockerPodArgs{
		ClusterName: args.ClusterName,
		Namespace:   namespace,
		NodeName:    args.NodeName,
		Image:       image,
	})
}

func (a *Activities) ensureIdleBlockerPod(ctx context.Context, args createIdleBlockerPodArgs) (*createIdleBlockerPodResult, error) {
	logger := activity.GetLogger(ctx)

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}

	image := args.Image
	if image == "" {
		image = defaultIdleBlockerImage
	}

	podName := idleBlockerPodName(args.NodeName)

	existingPod, err := clientset.CoreV1().Pods(args.Namespace).Get(ctx, podName, metaV1.GetOptions{})
	if err == nil {
		if existingPod.Labels[idleBlockerLabelKey] != idleBlockerLabelValue {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("pod with name %q already exists but is not a maestro idle-blocker pod", podName),
				nonRetryableErrorTypeConflictingIdleBlockerPod,
				nil)
		}
		if existingPod.Spec.NodeName != args.NodeName {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("idle-blocker pod %q is scheduled on node %q, not %q", podName, existingPod.Spec.NodeName, args.NodeName),
				nonRetryableErrorTypeConflictingIdleBlockerPod,
				nil)
		}
		logger.Info("Found existing idle-blocker pod", "pod_name", podName, "phase", existingPod.Status.Phase)
		if existingPod.Status.Phase != coreV1.PodRunning {
			if waitErr := a.waitForPodRunning(ctx, clientset, args.Namespace, podName); waitErr != nil {
				return nil, temporalutil.WrapAsNonRetryable(waitErr, "existing idle-blocker pod failed to reach Running state")
			}
		}
		return &createIdleBlockerPodResult{PodName: podName}, nil
	}
	if !k8serrors.IsNotFound(err) {
		return nil, fmt.Errorf("couldn't check for existing idle-blocker pod: %w", err)
	}

	pod := newIdleBlockerPod(podName, args.Namespace, args.NodeName, image)
	if _, createErr := clientset.CoreV1().Pods(args.Namespace).Create(ctx, pod, metaV1.CreateOptions{}); createErr != nil {
		if k8serrors.IsInvalid(createErr) || k8serrors.IsForbidden(createErr) {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("couldn't create idle-blocker pod: %v", createErr),
				nonRetryableErrorTypePodCreation,
				createErr)
		}
		return nil, fmt.Errorf("couldn't create idle-blocker pod: %w", createErr)
	}
	logger.Info("Created idle-blocker pod", "pod_name", podName, "node", args.NodeName)

	if err := a.waitForPodRunning(ctx, clientset, args.Namespace, podName); err != nil {
		return nil, temporalutil.WrapAsNonRetryable(err, "idle-blocker pod failed to reach Running state")
	}

	return &createIdleBlockerPodResult{PodName: podName}, nil
}

func (a *Activities) deleteIdleBlockerPod(ctx context.Context, args deleteIdleBlockerPodArgs) (*deleteIdleBlockerPodResult, error) {
	if err := a.checkIdleBlockerEnabled(); err != nil {
		return nil, err
	}

	namespace, err := a.resolveIdleBlockerNamespace(ctx, args.ClusterName, args.NodeName, args.Namespace)
	if err != nil {
		return nil, err
	}

	node, err := a.nodeInstanceFromName(ctx, args.ClusterName, args.NodeName)
	if err != nil {
		return nil, err
	}

	if err := a.releaseIdleBlockerIntent(ctx, args.ClusterName, node.UID); err != nil {
		if errors.Is(err, errIdleBlockerIntentNotFound) {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("can't release idle blocker for node %s: %v", args.NodeName, err),
				nonRetryableErrorTypeIdleBlockerIntentNotFound,
				err)
		}
		return nil, err
	}

	podName := idleBlockerPodName(args.NodeName)
	if _, deleteErr := a.deletePod(ctx, deletePodArgs{
		ClusterName:     args.ClusterName,
		Namespace:       namespace,
		PodName:         podName,
		WaitForDeletion: args.WaitForDeletion,
	}); deleteErr != nil {
		return nil, deleteErr
	}
	return &deleteIdleBlockerPodResult{}, nil
}

func (a *Activities) listIdleBlockerPods(ctx context.Context, args listIdleBlockerPodsArgs) (*listIdleBlockerPodsResult, error) {
	if err := a.checkIdleBlockerEnabled(); err != nil {
		return nil, err
	}

	namespace, err := a.resolveIdleBlockerNamespace(ctx, args.ClusterName, args.NodeName, args.Namespace)
	if err != nil {
		return nil, err
	}

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}

	podList, err := clientset.CoreV1().Pods(namespace).List(ctx, metaV1.ListOptions{
		LabelSelector: idleBlockerLabelKey + "=" + idleBlockerLabelValue,
		FieldSelector: "spec.nodeName=" + args.NodeName,
	})
	if err != nil {
		return nil, fmt.Errorf("couldn't list idle-blocker pods on node %s: %w", args.NodeName, err)
	}

	pods := make([]coreV1.Pod, 0, len(podList.Items))
	for i := range podList.Items {
		if podList.Items[i].Spec.NodeName == args.NodeName {
			pods = append(pods, podList.Items[i])
		}
	}

	return &listIdleBlockerPodsResult{Pods: pods}, nil
}
