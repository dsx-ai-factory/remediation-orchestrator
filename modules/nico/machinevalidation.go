// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"net/http"
	"net/url"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// NICo REST proxies on-demand machine validation to the site's core, so it
// needs the Provider Admin role but no admin gRPC channel. Runs come back as
// NICo's JSON: validationID, status.state, status.total and so on.

type machineValidationArgs struct {
	DataHall  string `json:"data_hall"`
	MachineID string `json:"machine_id"`
}

func machineValidationPath(machineID string) string {
	return "nico/machine/" + url.PathEscape(machineID) + "/validation/run"
}

// StartMachineValidationActivity returns the accepted run as NICo JSON. Only a refusal (408, 425, 429)
// or a failure before sending is retried; anything NICo may have received fails without a retry.
func (a *activities) StartMachineValidationActivity(ctx context.Context, args machineValidationArgs) (*map[string]any, error) {
	_, c, err := a.routeClient(args.DataHall)
	if err != nil {
		return nil, err
	}
	var run map[string]any
	if err := c.doJSON(ctx, http.MethodPost, machineValidationPath(args.MachineID), nil, struct{}{}, &run, http.StatusAccepted); err != nil {
		return nil, classifySubmissionError(err)
	}
	return &run, nil
}

// ListMachineValidationRunsActivity returns every run of the machine, history included, as NICo JSON.
// 408, 425, 429, 5xx and transport failures are retried; other 4xx responses are not.
func (a *activities) ListMachineValidationRunsActivity(ctx context.Context, args machineValidationArgs) (*[]map[string]any, error) {
	_, c, err := a.routeClient(args.DataHall)
	if err != nil {
		return nil, err
	}
	var runs []map[string]any
	if err := c.doJSON(ctx, http.MethodGet, machineValidationPath(args.MachineID), nil, nil, &runs, http.StatusOK); err != nil {
		return nil, classifyNICoActivityError(err)
	}
	return &runs, nil
}

func (m *Module) registerMachineValidationActivities(w worker.Worker, moduleName string) {
	m.startMachineValidationActFn = temporalutil.RegisterActivity(w, moduleName, "start_machine_validation",
		m.activities.StartMachineValidationActivity, temporalutil.DefaultFastTimeout)
	m.listMachineValidationRunsActFn = temporalutil.RegisterActivity(w, moduleName, "list_machine_validation_runs",
		m.activities.ListMachineValidationRunsActivity, temporalutil.DefaultFastTimeout)
}

func (m *Module) addMachineValidationBindings(dict scriptrt.StarDict) {
	params := []scriptrt.Param{{Name: "data_hall", Doc: dataHallParamDoc}, {Name: "machine_id", Doc: "NICo machine ID."}}
	dict["start_machine_validation"] = scriptrt.MakeStarFn(
		"Start an on-demand NICo validation run via REST (POST .../machine/{id}/validation/run). "+
			"The host must be Ready or Failed. A request NICo may have received is not retried. "+
			"Example: run_id = nico.start_machine_validation('dh1', 'machine-1')['validationID']",
		params,
		[]scriptrt.Return{{Name: "run", Doc: "The accepted run as NICo JSON; match its validationID in list_machine_validation_runs."}},
		func(ctx workflow.Context, dataHall, machineID string) (map[string]any, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			run, err := m.startMachineValidationActFn(ctx, machineValidationArgs{DataHall: dataHall, MachineID: machineID}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return *run, nil
		},
	)
	dict["list_machine_validation_runs"] = scriptrt.MakeStarFn(
		"List every NICo validation run of a machine, history included, via REST (GET .../machine/{id}/validation/run). "+
			"status.state is Started or InProgress, then Success, Failed or Skipped. "+
			"Example: [r['status']['state'] for r in nico.list_machine_validation_runs('dh1', 'machine-1') if r['validationID'] == run_id]",
		params,
		[]scriptrt.Return{{Name: "runs", Doc: "The runs as NICo JSON."}},
		func(ctx workflow.Context, dataHall, machineID string) ([]map[string]any, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			runs, err := m.listMachineValidationRunsActFn(ctx, machineValidationArgs{DataHall: dataHall, MachineID: machineID}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return *runs, nil
		},
	)
}
