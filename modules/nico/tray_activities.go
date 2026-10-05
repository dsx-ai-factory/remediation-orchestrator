// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"

	"go.temporal.io/sdk/activity"
)

// --- reads ---

func (a *activities) ListTraysActivity(ctx context.Context, args ListTraysArgs) (*ListTraysResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	trays, err := entry.client.ListTrays(ctx, args)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	if trays == nil {
		trays = []*Tray{}
	}
	activity.GetLogger(ctx).Info("nico.list_trays: ok",
		"cluster", entry.cluster, "site_id", args.SiteID, "count", len(trays))
	return &ListTraysResult{Trays: trays}, nil
}

func (a *activities) GetTrayActivity(ctx context.Context, args GetTrayArgs) (*GetTrayResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	tray, err := entry.client.GetTray(ctx, args.TrayID, args.SiteID)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.get_tray: ok", "cluster", entry.cluster, "tray_id", args.TrayID)
	return &GetTrayResult{Tray: tray}, nil
}

func (a *activities) ValidateTraysActivity(ctx context.Context, args ValidateTraysArgs) (*ValidateTraysResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	validation, err := entry.client.ValidateTrays(ctx, args)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.validate_trays: ok",
		"cluster", entry.cluster, "site_id", args.SiteID, "total_diffs", validation.TotalDiffs)
	return &ValidateTraysResult{Validation: validation}, nil
}

func (a *activities) ValidateTrayActivity(ctx context.Context, args ValidateTrayArgs) (*ValidateTrayResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	validation, err := entry.client.ValidateTray(ctx, args.TrayID, args.SiteID)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.validate_tray: ok",
		"cluster", entry.cluster, "tray_id", args.TrayID, "total_diffs", validation.TotalDiffs)
	return &ValidateTrayResult{Validation: validation}, nil
}

// --- task-creating operations ---

func (a *activities) FirmwareUpdateTrayActivity(ctx context.Context, args FirmwareUpdateTrayArgs) (*FirmwareUpdateTrayResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	taskID, err := entry.client.FirmwareUpdateTray(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.firmware_update_tray: error",
			"cluster", entry.cluster, "tray_id", args.TrayID, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	activity.GetLogger(ctx).Info("nico.firmware_update_tray: accepted",
		"cluster", entry.cluster, "tray_id", args.TrayID, "task_id", taskID)
	return &FirmwareUpdateTrayResult{TaskID: taskID}, nil
}

func (a *activities) FirmwareUpdateTraysActivity(ctx context.Context, args FirmwareUpdateTraysArgs) (*FirmwareUpdateTraysResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	taskIDs, err := entry.client.FirmwareUpdateTrays(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.firmware_update_trays: error",
			"cluster", entry.cluster, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	if taskIDs == nil {
		taskIDs = []string{}
	}
	activity.GetLogger(ctx).Info("nico.firmware_update_trays: accepted",
		"cluster", entry.cluster, "task_count", len(taskIDs))
	return &FirmwareUpdateTraysResult{TaskIDs: taskIDs}, nil
}

func (a *activities) PowerControlTrayActivity(ctx context.Context, args PowerControlTrayArgs) (*PowerControlTrayResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	taskID, err := entry.client.PowerControlTray(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.power_cycle_tray: error",
			"cluster", entry.cluster, "tray_id", args.TrayID, "state", args.State, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	activity.GetLogger(ctx).Info("nico.power_cycle_tray: accepted",
		"cluster", entry.cluster, "tray_id", args.TrayID, "state", args.State, "task_id", taskID)
	return &PowerControlTrayResult{TaskID: taskID}, nil
}

func (a *activities) PowerControlTraysActivity(ctx context.Context, args PowerControlTraysArgs) (*PowerControlTraysResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	taskIDs, err := entry.client.PowerControlTrays(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.power_cycle_trays: error",
			"cluster", entry.cluster, "state", args.State, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	if taskIDs == nil {
		taskIDs = []string{}
	}
	activity.GetLogger(ctx).Info("nico.power_cycle_trays: accepted",
		"cluster", entry.cluster, "state", args.State, "task_count", len(taskIDs))
	return &PowerControlTraysResult{TaskIDs: taskIDs}, nil
}
