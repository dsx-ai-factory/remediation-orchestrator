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
	"fmt"
	"net/http"
	"net/url"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// --- NICo machine health reports ---
//
// Racks and trays are validated by comparing expected against actual state.
// Machines are not: NICo reports their health as a list of probe results, one
// entry per reporting source. This is the machine-level counterpart to
// validate_racks and validate_trays.
//
// Unlike the rack and tray endpoints this one is machine-scoped and takes no
// site, so it resolves a data hall the same way the other machine bindings do.

const (
	// HealthReportModeMerge adds this source's findings to what NICo already
	// holds for the machine.
	HealthReportModeMerge = "Merge"
	// HealthReportModeReplace makes this source's findings authoritative,
	// dropping anything it previously reported.
	HealthReportModeReplace = "Replace"
)

// HealthProbe is one check that passed. NICo reports only the identity of a
// success, so there is no message to go with it.
type HealthProbe struct {
	ID     string `json:"id"`
	Target string `json:"target,omitempty"`
}

func (p *HealthProbe) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":     scriptrt.MakeStarValue("Probe identifier that succeeded", p.ID),
		"target": scriptrt.MakeStarValue("What the probe checked (interface name, BMC IP, ...)", p.Target),
	}
}

// MachineHealthReport is one reporting source's view of a machine.
type MachineHealthReport struct {
	Source      string         `json:"source,omitempty"`
	Mode        string         `json:"mode,omitempty"`
	TriggeredBy string         `json:"triggeredBy,omitempty"`
	ObservedAt  string         `json:"observedAt,omitempty"`
	Successes   []*HealthProbe `json:"successes,omitempty"`
	Alerts      []*Alert       `json:"alerts,omitempty"`
}

func (r *MachineHealthReport) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"source":       scriptrt.MakeStarValue("Reporting source (e.g. carbide-hw-health)", r.Source),
		"mode":         scriptrt.MakeStarValue("Whether this source merges with or replaces prior findings (Merge or Replace)", r.Mode),
		"triggered_by": scriptrt.MakeStarValue("What triggered the report", r.TriggeredBy),
		"observed_at":  scriptrt.MakeStarValue("ISO-8601 timestamp the report was observed", r.ObservedAt),
		"successes":    scriptrt.MakeStarValue("Probes that passed", r.Successes),
		"alerts":       scriptrt.MakeStarValue("Alerts this source is currently reporting", r.Alerts),
		"healthy":      scriptrt.MakeStarValue("Whether this source reports no alerts", len(r.Alerts) == 0),
	}
}

type MachineHealthReportsArgs struct {
	MachineID string `json:"machine_id"`
	DataHall  string `json:"data_hall,omitempty"`
}

type MachineHealthReportsResult struct {
	Success bool                   `json:"success"`
	Error   string                 `json:"error,omitempty"`
	Cluster string                 `json:"cluster,omitempty"`
	Reports []*MachineHealthReport `json:"reports,omitempty"`
	Count   int                    `json:"count"`
}

// flatAlerts collects every alert across every reporting source, which is what
// a caller deciding whether a machine is fit to update actually wants.
func (r *MachineHealthReportsResult) flatAlerts() []*Alert {
	var out []*Alert
	for _, report := range r.Reports {
		out = append(out, report.Alerts...)
	}
	return out
}

func (r *MachineHealthReportsResult) Attrs() scriptrt.StarDict {
	reports := make([]interface{}, len(r.Reports))
	for i, report := range r.Reports {
		reports[i] = report
	}
	flatAlerts := r.flatAlerts()
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":   scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster": scriptrt.MakeStarValue("Source data hall label", r.Cluster),
		"reports": scriptrt.MakeStarValue("Health reports, one per reporting source", r.Reports),
		"count":   scriptrt.MakeStarValue("Number of reports returned", r.Count),
		"alerts":  scriptrt.MakeStarValue("Convenience: every alert flattened across all reports", flatAlerts),
	}
}

// MachineHealthReports fetches every health report for one machine via
// GET /v2/org/<org>/nico/machine/<id>/health-report. The endpoint takes no
// site, because a machine id already identifies one.
func (c *client) MachineHealthReports(ctx context.Context, machineID string) ([]*MachineHealthReport, error) {
	const operation = "machine_health_reports"
	if machineID == "" {
		return nil, &definitiveResponseError{msg: operation + ": machine id is required"}
	}

	var reports []*MachineHealthReport
	if err := c.doJSON(ctx, "GET", "nico/machine/"+url.PathEscape(machineID)+"/health-report",
		nil, nil, &reports, http.StatusOK); err != nil {
		return nil, err
	}
	return reports, nil
}

func (a *activities) MachineHealthReportsActivity(
	ctx context.Context, args MachineHealthReportsArgs,
) (*MachineHealthReportsResult, error) {
	log := activity.GetLogger(ctx)
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}

	reports, err := client.MachineHealthReports(ctx, args.MachineID)
	if err != nil {
		log.Info("nico.machine_health_reports: error",
			"cluster", entry.cluster, "machine_id", args.MachineID, "error", err.Error())
		return &MachineHealthReportsResult{Success: false, Error: err.Error(), Cluster: entry.cluster}, classifyNICoActivityError(err)
	}
	result := &MachineHealthReportsResult{
		Success: true, Cluster: entry.cluster, Reports: reports, Count: len(reports),
	}
	log.Info("nico.machine_health_reports: ok",
		"cluster", entry.cluster, "machine_id", args.MachineID,
		"report_count", len(reports), "alert_count", len(result.flatAlerts()))
	return result, nil
}

func (m *Module) registerHealthReportActivities(w worker.Worker, moduleName string) {
	m.machineHealthReportsActFn = temporalutil.RegisterActivity(
		w, moduleName, "machine_health_reports",
		m.activities.MachineHealthReportsActivity, temporalutil.DefaultFastTimeout,
	)
}

func healthReportStarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("One reporting source's health view of a machine", &MachineHealthReport{}),
		scriptrt.MakeStarType("A health probe that passed", &HealthProbe{}),
		scriptrt.MakeStarType("Result of nico.machine_health_reports()", &MachineHealthReportsResult{}),
	}
}

func (m *Module) addHealthReportBindings(dict scriptrt.StarDict) {
	dict["machine_health_reports"] = scriptrt.MakeStarFn(
		"Read every health report for one machine, one per reporting source. This is how machines are validated: "+
			"racks and trays compare expected against actual state, while machines report probe results. "+
			"Use .healthy for the simple case, or .alerts for every alert flattened across sources.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "machine_id", Doc: "NICo machine ID."},
		},
		[]scriptrt.Return{
			{Name: "result", Doc: "MachineHealthReportsResult with .success, .reports, .alerts, .healthy."},
		},
		func(ctx workflow.Context, dataHall, machineID string) (*MachineHealthReportsResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.machineHealthReportsActFn(ctx, MachineHealthReportsArgs{
				MachineID: machineID, DataHall: dataHall,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("machine_health_reports activity failed: %w", err)
			}
			return result, nil
		},
	)
}
