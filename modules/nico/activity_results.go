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

// Activities return named structs rather than bare values so a result can gain
// a field without changing every caller's signature. Bindings unwrap them.

type ListRacksResult struct {
	Racks []*Rack `json:"racks"`
}

type GetRackResult struct {
	Rack *Rack `json:"rack"`
}

type ValidateRacksResult struct {
	Validation *RackValidationResult `json:"validation"`
}

type ValidateRackResult struct {
	Validation *RackValidationResult `json:"validation"`
}

type FirmwareUpdateRackResult struct {
	TaskID string `json:"task_id"`
}

type FirmwareUpdateRacksResult struct {
	TaskIDs []string `json:"task_ids"`
}

type PowerControlRackResult struct {
	TaskID string `json:"task_id"`
}

type PowerControlRacksResult struct {
	TaskIDs []string `json:"task_ids"`
}

// ListRackTasksResult carries one page of rack tasks. The activity normalizes
// a null task collection from NICo to an empty list.
type ListRackTasksResult struct {
	Tasks []*Task `json:"tasks"`
}

type GetTaskResult struct {
	Task *Task `json:"task"`
}

type WaitForTaskResult struct {
	Task *Task `json:"task"`
}

type ListTraysResult struct {
	Trays []*Tray `json:"trays"`
}

type GetTrayResult struct {
	Tray *Tray `json:"tray"`
}

type ValidateTraysResult struct {
	Validation *RackValidationResult `json:"validation"`
}

type ValidateTrayResult struct {
	Validation *RackValidationResult `json:"validation"`
}

type FirmwareUpdateTrayResult struct {
	TaskID string `json:"task_id"`
}

type FirmwareUpdateTraysResult struct {
	TaskIDs []string `json:"task_ids"`
}

type PowerControlTrayResult struct {
	TaskID string `json:"task_id"`
}

type PowerControlTraysResult struct {
	TaskIDs []string `json:"task_ids"`
}

type ListTaskRunsResult struct {
	TaskRuns []*TaskRun `json:"task_runs"`
}

type GetTaskRunResult struct {
	TaskRun *TaskRun `json:"task_run"`
}

type CreateTaskRunResult struct {
	TaskRun *TaskRun `json:"task_run"`
}

type PauseTaskRunResult struct {
	TaskRun *TaskRun `json:"task_run"`
}

type ResumeTaskRunResult struct {
	TaskRun *TaskRun `json:"task_run"`
}

type AdvanceTaskRunResult struct {
	TaskRun *TaskRun `json:"task_run"`
}

type CancelTaskRunResult struct {
	TaskRun *TaskRun `json:"task_run"`
}

type WaitForTaskRunResult struct {
	TaskRun *TaskRun `json:"task_run"`
}

type ListTaskRunTargetsResult struct {
	Targets []*TaskRunTarget `json:"targets"`
}
