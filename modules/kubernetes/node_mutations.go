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
	"encoding/json"
	"fmt"

	"go.temporal.io/sdk/temporal"
	coreV1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
)

const nonRetryableErrorTypeNodeMutation = "KubernetesNodeMutationError"

type (
	setNodeStatusConditionArgs struct {
		ClusterName   string                   `json:"cluster_name"`
		NodeName      string                   `json:"node_name"`
		ConditionType coreV1.NodeConditionType `json:"condition_type"`
		Status        coreV1.ConditionStatus   `json:"status"`
		Reason        string                   `json:"reason"`
		Message       string                   `json:"message"`
	}
	setNodeStatusConditionResult struct {
		Success bool `json:"success"`
	}
	removeNodeStatusConditionArgs struct {
		ClusterName   string                   `json:"cluster_name"`
		NodeName      string                   `json:"node_name"`
		ConditionType coreV1.NodeConditionType `json:"condition_type"`
	}
	removeNodeStatusConditionResult struct {
		Success bool `json:"success"`
	}
	setNodeLabelArgs struct {
		ClusterName string `json:"cluster_name"`
		NodeName    string `json:"node_name"`
		Key         string `json:"key"`
		Value       string `json:"value"`
	}
	setNodeLabelResult struct {
		Success bool `json:"success"`
	}
	removeNodeLabelArgs struct {
		ClusterName string `json:"cluster_name"`
		NodeName    string `json:"node_name"`
		Key         string `json:"key"`
	}
	removeNodeLabelResult struct {
		Success bool `json:"success"`
	}
	nodeConditionStrategicMergePatch struct {
		Patch              string                   `json:"$patch,omitempty"`
		Type               coreV1.NodeConditionType `json:"type"`
		Status             *coreV1.ConditionStatus  `json:"status,omitempty"`
		LastHeartbeatTime  *metaV1.Time             `json:"lastHeartbeatTime,omitempty"`
		LastTransitionTime *metaV1.Time             `json:"lastTransitionTime,omitempty"`
		Reason             *string                  `json:"reason,omitempty"`
		Message            *string                  `json:"message,omitempty"`
	}
)

func (a *Activities) setNodeStatusCondition(ctx context.Context, args setNodeStatusConditionArgs) (*setNodeStatusConditionResult, error) {
	if args.NodeName == "" {
		return nil, invalidNodeMutationArgsError("node name is required")
	}
	if args.ConditionType == "" {
		return nil, invalidNodeMutationArgsError("condition type is required")
	}
	switch args.Status {
	case coreV1.ConditionTrue, coreV1.ConditionFalse, coreV1.ConditionUnknown:
	default:
		return nil, invalidNodeMutationArgsError(fmt.Sprintf("invalid condition status %q", args.Status))
	}

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}
	nodes := clientset.CoreV1().Nodes()

	err = retry.RetryOnConflict(retry.DefaultRetry, func() error {
		node, getErr := nodes.Get(ctx, args.NodeName, metaV1.GetOptions{})
		if getErr != nil {
			return getErr
		}

		now := metaV1.Now()
		transitionTime := now
		for _, condition := range node.Status.Conditions {
			if condition.Type == args.ConditionType && condition.Status == args.Status {
				transitionTime = condition.LastTransitionTime
				break
			}
		}

		patch, marshalErr := json.Marshal(map[string]any{
			"metadata": map[string]string{"resourceVersion": node.ResourceVersion},
			"status": map[string]any{"conditions": []nodeConditionStrategicMergePatch{{
				Type:               args.ConditionType,
				Status:             &args.Status,
				LastHeartbeatTime:  &now,
				LastTransitionTime: &transitionTime,
				Reason:             &args.Reason,
				Message:            &args.Message,
			}}},
		})
		if marshalErr != nil {
			return fmt.Errorf("couldn't marshal node condition patch: %w", marshalErr)
		}

		_, patchErr := nodes.Patch(ctx, args.NodeName, types.StrategicMergePatchType, patch, metaV1.PatchOptions{}, "status")
		return patchErr
	})
	if err != nil {
		return nil, wrapNodeMutationError(err, "couldn't set condition %q on node %q", args.ConditionType, args.NodeName)
	}

	return &setNodeStatusConditionResult{Success: true}, nil
}

func (a *Activities) removeNodeStatusCondition(ctx context.Context, args removeNodeStatusConditionArgs) (*removeNodeStatusConditionResult, error) {
	if args.NodeName == "" {
		return nil, invalidNodeMutationArgsError("node name is required")
	}
	if args.ConditionType == "" {
		return nil, invalidNodeMutationArgsError("condition type is required")
	}

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}
	nodes := clientset.CoreV1().Nodes()

	patch, err := json.Marshal(map[string]any{
		"status": map[string]any{"conditions": []nodeConditionStrategicMergePatch{{
			Patch: "delete",
			Type:  args.ConditionType,
		}}},
	})
	if err != nil {
		return nil, fmt.Errorf("couldn't marshal node condition patch: %w", err)
	}
	_, err = nodes.Patch(ctx, args.NodeName, types.StrategicMergePatchType, patch, metaV1.PatchOptions{}, "status")
	if err != nil {
		return nil, wrapNodeMutationError(err, "couldn't remove condition %q from node %q", args.ConditionType, args.NodeName)
	}

	return &removeNodeStatusConditionResult{Success: true}, nil
}

func (a *Activities) setNodeLabel(ctx context.Context, args setNodeLabelArgs) (*setNodeLabelResult, error) {
	if args.NodeName == "" {
		return nil, invalidNodeMutationArgsError("node name is required")
	}
	if args.Key == "" {
		return nil, invalidNodeMutationArgsError("label key is required")
	}

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}
	nodes := clientset.CoreV1().Nodes()

	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"labels": map[string]string{args.Key: args.Value}},
	})
	if err != nil {
		return nil, fmt.Errorf("couldn't marshal node label patch: %w", err)
	}
	_, err = nodes.Patch(ctx, args.NodeName, types.StrategicMergePatchType, patch, metaV1.PatchOptions{})
	if err != nil {
		return nil, wrapNodeMutationError(err, "couldn't set label %q on node %q", args.Key, args.NodeName)
	}

	return &setNodeLabelResult{Success: true}, nil
}

func (a *Activities) removeNodeLabel(ctx context.Context, args removeNodeLabelArgs) (*removeNodeLabelResult, error) {
	if args.NodeName == "" {
		return nil, invalidNodeMutationArgsError("node name is required")
	}
	if args.Key == "" {
		return nil, invalidNodeMutationArgsError("label key is required")
	}

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get clientset: %w", err)
	}
	nodes := clientset.CoreV1().Nodes()

	patch, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"labels": map[string]any{args.Key: nil}},
	})
	if err != nil {
		return nil, fmt.Errorf("couldn't marshal node label patch: %w", err)
	}
	_, err = nodes.Patch(ctx, args.NodeName, types.StrategicMergePatchType, patch, metaV1.PatchOptions{})
	if err != nil {
		return nil, wrapNodeMutationError(err, "couldn't remove label %q from node %q", args.Key, args.NodeName)
	}

	return &removeNodeLabelResult{Success: true}, nil
}

func invalidNodeMutationArgsError(message string) error {
	return temporal.NewNonRetryableApplicationError(message, nonRetryableErrorTypeInvalidArgs, nil)
}

func wrapNodeMutationError(err error, format string, args ...any) error {
	message := fmt.Sprintf(format, args...)
	if k8serrors.IsInvalid(err) || k8serrors.IsBadRequest(err) || k8serrors.IsForbidden(err) || k8serrors.IsNotFound(err) {
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("%s: %v", message, err),
			nonRetryableErrorTypeNodeMutation,
			err,
		)
	}
	return fmt.Errorf("%s: %w", message, err)
}
