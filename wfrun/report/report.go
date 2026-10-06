// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package report is a compatibility surface for Remediation Orchestrator's runbook module.
package report

import (
	"bytes"
	"encoding/json"
	"log/slog"
)

const SCHEMA_VERSION = "v1.5.0"

type ResultsReport struct {
	Result    string `json:"result,omitempty" jsonschema:"required"`
	Category  string `json:"category,omitempty"`
	Message   string `json:"message,omitempty"`
	ExitCode  int    `json:"exit_code,omitempty"`
	Retryable bool   `json:"retryable"`

	Attempts  []AttemptReport `json:"attempts,omitempty"`
	Wfrun     WfrunReport     `json:"wfrun,omitempty"`
	Shoreline ShorelineReport `json:"shoreline,omitempty"`
	Temporal  TemporalReport  `json:"temporal,omitempty"`

	Schema string `json:"schema" jsonschema:"required"`
}

func (rr *ResultsReport) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("result", rr.Result),
		slog.String("category", rr.Category),
		slog.String("message", rr.Message),
		slog.Int("exit_code", rr.ExitCode),
		slog.Bool("retryable", rr.Retryable),
		slog.Any("attempts", rr.Attempts),
		slog.Any("wfrun", rr.Wfrun),
		slog.Any("shoreline", rr.Shoreline),
	)
}

func (rr *ResultsReport) ToCompactJSON() (string, error) {
	data, err := json.Marshal(rr)
	if err != nil {
		return "", err
	}
	compact := new(bytes.Buffer)
	if err := json.Compact(compact, data); err != nil {
		return "", err
	}
	return compact.String(), nil
}

type AttemptReport struct {
	Attempt   int    `json:"attempt" jsonschema:"required"`
	Result    string `json:"result,omitempty" jsonschema:"required"`
	Category  string `json:"category,omitempty"`
	Message   string `json:"message,omitempty"`
	Retryable bool   `json:"retryable" jsonschema:"required"`
}

func (r AttemptReport) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Int("attempt", r.Attempt),
		slog.String("result", r.Result),
		slog.String("category", r.Category),
		slog.String("message", r.Message),
		slog.Bool("retryable", r.Retryable),
	)
}

type Timing struct {
	Name     string `json:"name,omitempty"`
	Duration string `json:"duration,omitempty"`
}

type WfrunReport struct {
	Name     string   `json:"name,omitempty" jsonschema:"required"`
	Image    string   `json:"image,omitempty" jsonschema:"required"`
	Command  string   `json:"command,omitempty" jsonschema:"required"`
	Version  string   `json:"version,omitempty" jsonschema:"required"`
	Start    string   `json:"start,omitempty" jsonschema:"required"`
	End      string   `json:"end,omitempty" jsonschema:"required"`
	ExitCode int      `json:"exit_code,omitempty"`
	Timings  []Timing `json:"timings,omitempty" jsonschema:"required"`
	Trace    string   `json:"trace,omitempty"`
}

func (r WfrunReport) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("name", r.Name),
		slog.String("image", r.Image),
		slog.String("command", r.Command),
		slog.String("version", r.Version),
		slog.String("start", r.Start),
		slog.String("end", r.End),
		slog.Int("exit_code", r.ExitCode),
		slog.Any("timings", r.Timings),
	)
}

type ShorelineReport struct {
	NodeId         string `json:"node_id,omitempty"`
	DataCenterName string `json:"datacenter_name,omitempty"`
	NotebookId     string `json:"notebook_id,omitempty"`
	NotebookRunId  string `json:"notebook_run_id,omitempty"`
	NotebookUrl    string `json:"notebook_url,omitempty"`
	NotebookRunUrl string `json:"notebook_run_url,omitempty"`
	UserId         string `json:"user_id,omitempty"`
}

func (r ShorelineReport) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("node_id", r.NodeId),
		slog.String("datacenter_name", r.DataCenterName),
		slog.String("notebook_id", r.NotebookId),
		slog.String("notebook_run_id", r.NotebookRunId),
		slog.String("notebook_url", r.NotebookUrl),
		slog.String("notebook_run_url", r.NotebookRunUrl),
		slog.String("user_id", r.UserId),
	)
}

type TemporalReport struct {
	WorkflowId string `json:"workflow_id,omitempty"`
	RunId      string `json:"run_id,omitempty"`
}
