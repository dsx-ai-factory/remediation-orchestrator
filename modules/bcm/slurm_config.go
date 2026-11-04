// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bcm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
)

type isSlurmConfigFrozenArgs struct{}

type isSlurmConfigFrozenResult struct {
	Frozen bool
}

func (bcma *bcmActivities) isSlurmConfigFrozen(ctx context.Context, _ isSlurmConfigFrozenArgs) (*isSlurmConfigFrozenResult, error) {
	if bcma.config.SlurmConfigFrozen {
		return &isSlurmConfigFrozenResult{Frozen: true}, nil
	}
	resp, err := bcma.invokeRPC(ctx, "cmjob", "getWlmClusters", []interface{}{})
	if err != nil {
		return nil, fmt.Errorf("failed to get BCM workload managers: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("getWlmClusters returned HTTP %d", resp.StatusCode)
	}
	var clusters []struct {
		ChildType     string `json:"childType"`
		Etc           string `json:"etc"`
		PrimaryServer string `json:"primaryServer"`
	}
	if err = json.NewDecoder(resp.Body).Decode(&clusters); err != nil {
		return nil, fmt.Errorf("failed to decode BCM workload managers: %w", err)
	}
	var directory, controller string
	count := 0
	for _, cluster := range clusters {
		if cluster.ChildType == "SlurmWlmCluster" {
			count++
			directory, controller = cluster.Etc, cluster.PrimaryServer
		}
	}
	// The module has no workload-manager selector; never guess which cluster owns the node.
	if count != 1 {
		return nil, fmt.Errorf("expected one BCM Slurm workload manager, found %d", count)
	}
	if !path.IsAbs(directory) || controller == "" {
		return nil, fmt.Errorf("BCM Slurm workload manager has no configuration directory or primary server")
	}
	configPath := path.Join(directory, "slurm.conf")
	fileResp, err := bcma.invokeRPC(ctx, BcmDeviceService, "getFileWriteInfo", []interface{}{[]string{controller}, []string{configPath}, false})
	if err != nil {
		return nil, fmt.Errorf("failed to get BCM Slurm file information: %w", err)
	}
	defer fileResp.Body.Close()
	if fileResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("getFileWriteInfo returned HTTP %d", fileResp.StatusCode)
	}
	var files []struct {
		Device string `json:"ref_device_uuid"`
		Path   string `json:"path"`
		Frozen *bool  `json:"frozen"`
	}
	if err = json.NewDecoder(fileResp.Body).Decode(&files); err != nil {
		return nil, fmt.Errorf("failed to decode BCM Slurm file information: %w", err)
	}
	// A missing file or frozen field is not evidence that BCM manages the file.
	if len(files) != 1 || files[0].Device != controller || files[0].Path != configPath || files[0].Frozen == nil {
		return nil, fmt.Errorf("BCM did not return an unambiguous frozen status for %s on %s", configPath, controller)
	}
	return &isSlurmConfigFrozenResult{Frozen: *files[0].Frozen}, nil
}
