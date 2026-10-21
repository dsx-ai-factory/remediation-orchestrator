// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
)

// apiRegisterRoutes registers the modules web API routes
func (mod *Module) apiRegisterRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /api/v1/insights/host_determination", rbac.ScopeNodeView, mod.apiHostDetermination)
	mux.HandleFunc("GET /api/v1/insights/irregular_hosts", rbac.ScopeNodeView, mod.apiIrregularHosts)
	mux.HandleFunc("GET /api/v1/insights/recidivous_hosts", rbac.ScopeNodeView, mod.apiRecidivousHosts)
	mux.HandleFunc("GET /api/v1/insights/node_routed", rbac.ScopeNodeView, mod.apiNodeRouted)
}

func setJSONDownloadHeader(w http.ResponseWriter, r *http.Request, filename string) {
	if r.URL.Query().Get("download") == "true" {
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	}
}

// apiHostDetermination is the schema returned by apiBroken
type apiHostDetermination []*HostDetermination

// apiHostDetermination returns the host determination of known hosts.
//
// @Summary Host determination
// @Description Host determination
// @Tags history
// @Produce json
// @Param download query bool false "Return the JSON response as a file attachment"
// @Success 200 {object} apiHostDetermination
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/insights/host_determination [get]
func (mod *Module) apiHostDetermination(w http.ResponseWriter, r *http.Request) {
	determinations, err := mod.HostDetermination(r.Context())
	if err == nil {
		// Sort determinations by clusterID and hostname to ensure consistent output order
		slices.SortStableFunc(determinations, func(a, b *HostDetermination) int {
			if n := strings.Compare(a.ClusterID, b.ClusterID); n != 0 {
				return n
			}
			return strings.Compare(a.Hostname, b.Hostname)
		})

		w.Header().Set("Content-Type", "application/json")
		setJSONDownloadHeader(w, r, "host_determination.json")
		err = json.NewEncoder(w).Encode(determinations)
	}
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// apiIrregularHosts is the schema returned by apiIrregularHosts
type apiIrregularHosts []*IrregularHost

// apiIrregularHosts returns the irregularity of known hosts.
//
// @Summary Irregular hosts
// @Description Irregular hosts
// @Tags history
// @Produce json
// @Param download query bool false "Return the JSON response as a file attachment"
// @Success 200 {object} apiIrregularHosts
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/insights/irregular_hosts [get]
func (mod *Module) apiIrregularHosts(w http.ResponseWriter, r *http.Request) {
	irregularities, err := mod.IrregularHosts(r.Context())
	if err == nil {
		// Sort irregularities by clusterID and hostname to ensure consistent output order
		slices.SortStableFunc(irregularities, func(a, b *IrregularHost) int {
			if n := strings.Compare(a.ClusterID, b.ClusterID); n != 0 {
				return n
			}
			return strings.Compare(a.Hostname, b.Hostname)
		})

		w.Header().Set("Content-Type", "application/json")
		setJSONDownloadHeader(w, r, "irregular_hosts.json")
		err = json.NewEncoder(w).Encode(irregularities)
	}
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

type RecidivousFailureDetail struct {
	Timestamp   string `json:"timestamp"`
	TriageClass string `json:"triage_class,omitempty"`
	DrainReason string `json:"drain_reason,omitempty"`
}

type RecidivousHost struct {
	ClusterID               string                    `json:"cluster_id"`
	Hostname                string                    `json:"hostname"`
	RecidivistIDField       string                    `json:"recidivist_id_field"`
	RecidivistID            string                    `json:"recidivist_id"`
	TimeWindowHours         int                       `json:"time_window_hours"`
	FailureHistory          []RecidivousFailureDetail `json:"failure_history"`
	RepeatCountThreshold    int                       `json:"repeat_count_threshold"`
	SameClassCountThreshold int                       `json:"same_class_count_threshold,omitempty"`
	RepeatClass             string                    `json:"repeat_class,omitempty"`
}

type apiRecidivists []*RecidivousHost

// apiRecidivousHosts returns the recidivous hosts.
//
// @Summary Recidivous hosts
// @Description Recidivous hosts
// @Tags history
// @Produce json
// @Param download query bool false "Return the JSON response as a file attachment"
// @Success 200 {object} apiRecidivists
// @Failure 400 {string} string "Bad Request"
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/insights/recidivous_hosts [get]
func (mod *Module) apiRecidivousHosts(w http.ResponseWriter, r *http.Request) {
	recidivists, err := mod.RecidivousHosts(r.Context())
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	setJSONDownloadHeader(w, r, "recidivous_hosts.json")
	err = json.NewEncoder(w).Encode(recidivists)
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// DashboardMetrics is the shared count payload feeding the operator
// dashboard's host-determination-derived gauges. `operational_count` is the
// Grafana "operational hosts" denominator (non-UNATTENDED, non-PROVIDER
// subdetermination); the per-gauge numerators (healthy, automation) sit
// alongside it so a single pass computes everything and a single embedded
// JSON serves both gauges.
type DashboardMetrics struct {
	OperationalCount int `json:"operational_count"`
	HealthyCount     int `json:"healthy_count"`
	AutomationCount  int `json:"automation_count"`
}

// isOperationalHost reports whether a host counts toward the cluster-wide gauge
// denominators — non-UNATTENDED hosts that aren't on the PROVIDER. This
// matches the Grafana panel formulas for the cluster health index and nodes
// in automation gauges.
func isOperationalHost(d *HostDetermination) bool {
	if d.Determination == DeterminationUnattended {
		return false
	}
	if d.Subdetermination == SubdeterminationBrokenProvider {
		return false
	}
	return true
}

func computeDashboardMetrics(determinations []*HostDetermination) DashboardMetrics {
	var m DashboardMetrics
	for _, d := range determinations {
		if !isOperationalHost(d) {
			continue
		}
		m.OperationalCount++
		if d.Determination == DeterminationHealthy {
			m.HealthyCount++
		}
		if d.Determination == DeterminationBroken && d.Subdetermination == SubdeterminationBrokenAutomation {
			m.AutomationCount++
		}
	}
	return m
}

func (mod *Module) apiNodeRouted(w http.ResponseWriter, r *http.Request) {
	from := time.Now().Add(-1 * time.Duration(mod.cfg.NodeRoutedConfig.QueryWindowHours) * time.Hour)
	to := time.Now()

	if fromStr := r.URL.Query().Get("from"); fromStr != "" {
		if parsed, err := time.Parse(time.RFC3339, fromStr); err == nil {
			from = parsed
		} else {
			http.Error(w, "invalid 'from' parameter: expected RFC3339 format", http.StatusBadRequest)
			return
		}
	}
	if toStr := r.URL.Query().Get("to"); toStr != "" {
		if parsed, err := time.Parse(time.RFC3339, toStr); err == nil {
			to = parsed
		} else {
			http.Error(w, "invalid 'to' parameter: expected RFC3339 format", http.StatusBadRequest)
			return
		}
	}

	summary, err := mod.calculateNodeRoutedRecords(r.Context(), from, to, from)
	if err == nil {
		w.Header().Set("Content-Type", "application/json")
		err = json.NewEncoder(w).Encode(summary)
	}
	if err != nil {
		mod.logger.Error(err.Error())
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
}
