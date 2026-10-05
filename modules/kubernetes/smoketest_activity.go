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
	"fmt"

	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const connectivityListLimit int64 = 1

type (
	checkConnectivityArgs struct {
		ClusterName string `json:"cluster_name"`
	}
	checkConnectivityResult struct {
		ClusterName   string `json:"cluster_name"`
		ServerVersion string `json:"server_version"`
		NodeCount     int    `json:"node_count"`
		PodCount      int    `json:"pod_count"`
	}
)

func (a *Activities) checkConnectivity(ctx context.Context, args checkConnectivityArgs) (*checkConnectivityResult, error) {
	if args.ClusterName == "" {
		return nil, fmt.Errorf("cluster name is required for the Kubernetes connectivity check")
	}
	if err := a.validateClusterAllowed(args.ClusterName); err != nil {
		return nil, err
	}

	clientset, err := a.ClientsetForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("connect to Kubernetes context %q: %w", args.ClusterName, err)
	}

	serverVersion, err := clientset.Discovery().ServerVersion()
	if err != nil {
		return nil, fmt.Errorf("discover Kubernetes server version for context %q: %w", args.ClusterName, err)
	}

	nodes, err := clientset.CoreV1().Nodes().List(ctx, metaV1.ListOptions{Limit: connectivityListLimit})
	if err != nil {
		return nil, fmt.Errorf("list Kubernetes nodes for context %q: %w", args.ClusterName, err)
	}

	pods, err := clientset.CoreV1().Pods(metaV1.NamespaceAll).List(ctx, metaV1.ListOptions{Limit: connectivityListLimit})
	if err != nil {
		return nil, fmt.Errorf("list Kubernetes pods for context %q: %w", args.ClusterName, err)
	}

	return &checkConnectivityResult{
		ClusterName:   args.ClusterName,
		ServerVersion: serverVersion.GitVersion,
		NodeCount:     len(nodes.Items),
		PodCount:      len(pods.Items),
	}, nil
}
