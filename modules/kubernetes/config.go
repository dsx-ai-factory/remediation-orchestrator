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
	"errors"
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"
)

type ModuleConfig struct {
	KubeConfigPath          string   `toml:"kube_config_path" json:"kube_config_path,omitempty"`
	SyncNodesInterval       string   `toml:"sync_nodes_interval" json:"sync_nodes_interval,omitempty"`
	CRStatusPollingInterval string   `toml:"cr_status_polling_interval" json:"cr_status_polling_interval,omitempty"`
	DomainLabelKey          string   `toml:"domain_label_key" json:"domain_label_key,omitempty"`
	ClusterNames            []string `toml:"cluster_names" json:"cluster_names,omitempty"`
	IdleBlockerEnabled      bool     `toml:"idle_blocker_enabled" json:"idle_blocker_enabled,omitempty"`
	IdleBlockerNamespace    string   `toml:"idle_blocker_namespace" json:"idle_blocker_namespace,omitempty"`
}

func (mc ModuleConfig) Validate() error {
	if mc.KubeConfigPath == "" {
		return fmt.Errorf("config must have kube config path")
	}
	if mc.SyncNodesInterval == "" {
		return fmt.Errorf("config must have sync nodes interval")
	}
	if _, err := time.ParseDuration(mc.SyncNodesInterval); err != nil {
		return fmt.Errorf("config must have valid sync nodes interval: %w", err)
	}
	if mc.CRStatusPollingInterval != "" {
		if _, err := time.ParseDuration(mc.CRStatusPollingInterval); err != nil {
			return fmt.Errorf("config must have valid cr status polling interval: %w", err)
		}
	}
	for _, clusterName := range mc.ClusterNames {
		if clusterName == "" {
			return fmt.Errorf("config cluster_names cannot include empty cluster names")
		}
	}
	return nil
}

func (mc *ModuleConfig) GetClusterNames(ctx workflow.Context) ([]string, error) {
	if mc == nil || len(mc.ClusterNames) == 0 {
		return nil, nil
	}

	var clusterNames []string
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return append([]string(nil), mc.ClusterNames...)
	})
	if err := encoded.Get(&clusterNames); err != nil {
		return nil, fmt.Errorf("failed to get cluster_names from SideEffect: %w", err)
	}
	return clusterNames, nil
}

func (mc *ModuleConfig) validateClusterAllowed(clusterName string) error {
	if mc == nil || clusterNameAllowed(mc.ClusterNames, clusterName) {
		return nil
	}
	return errors.New(unconfiguredClusterMessage(clusterName))
}

func (mc *ModuleConfig) validateClusterAllowedInWorkflow(ctx workflow.Context, clusterName string) error {
	clusterNames, err := mc.GetClusterNames(ctx)
	if err != nil {
		return err
	}
	if clusterNameAllowed(clusterNames, clusterName) {
		return nil
	}
	return errors.New(unconfiguredClusterMessage(clusterName))
}

func clusterNameAllowed(clusterNames []string, clusterName string) bool {
	if len(clusterNames) == 0 {
		return true
	}
	for _, configuredClusterName := range clusterNames {
		if configuredClusterName == clusterName {
			return true
		}
	}
	return false
}

func unconfiguredClusterMessage(clusterName string) string {
	return fmt.Sprintf("cluster %q is not configured in [modules.kubernetes] cluster_names", clusterName)
}

func (mc *ModuleConfig) IdleBlockerNamespaceOrDefault() string {
	if mc == nil || mc.IdleBlockerNamespace == "" {
		return "default"
	}
	return mc.IdleBlockerNamespace
}

func (mc *ModuleConfig) GetIdleBlockerNamespace(ctx workflow.Context) (string, error) {
	if mc == nil {
		return "default", nil
	}

	var namespace string
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return mc.IdleBlockerNamespaceOrDefault()
	})
	if err := encoded.Get(&namespace); err != nil {
		return "", fmt.Errorf("failed to get idle_blocker_namespace from SideEffect: %w", err)
	}
	return namespace, nil
}

func (mc *ModuleConfig) GetIdleBlockerEnabled(ctx workflow.Context) (bool, error) {
	if mc == nil {
		return false, nil
	}

	var enabled bool
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return mc.IdleBlockerEnabled
	})
	if err := encoded.Get(&enabled); err != nil {
		return false, fmt.Errorf("failed to get idle_blocker_enabled from SideEffect: %w", err)
	}
	return enabled, nil
}
