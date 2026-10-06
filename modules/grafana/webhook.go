// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package grafana

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// WebhookResponse is the JSON response returned by the webhook handler.
type WebhookResponse struct {
	Status           string   `json:"status"`
	AlertsReceived   int      `json:"alerts_received"`
	WorkflowsStarted int      `json:"workflows_started"`
	Errors           []string `json:"errors,omitempty"`
}

type webhookHandler struct {
	m       *module
	metrics *metrics
}

type authorizedEntrypoint struct {
	entrypoint *scriptrt.Entrypoint
	opts       *onAlertOpts
}

func newWebhookHandler(m *module) *webhookHandler {
	return &webhookHandler{m: m, metrics: newMetrics()}
}

// extractBearerToken extracts the token from an Authorization: Bearer header.
// Returns an empty string if the header is missing or malformed.
func extractBearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return ""
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return ""
	}
	return strings.TrimPrefix(auth, prefix)
}

func (h *webhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	entrypoints, err := h.authenticateEntrypoints(ctx, extractBearerToken(r))
	if err != nil {
		slog.ErrorContext(ctx, "failed to authenticate Grafana webhook", "error", err)
		http.Error(w, "Failed to authenticate webhook", http.StatusInternalServerError)
		return
	}
	if len(entrypoints) == 0 {
		http.Error(w, "Unauthorized: invalid or missing webhook token", http.StatusUnauthorized)
		return
	}

	maxSize := h.m.cfg.GetMaxPayloadSize()
	r.Body = http.MaxBytesReader(w, r.Body, maxSize)

	body, err := io.ReadAll(r.Body)
	if err != nil {
		if strings.Contains(err.Error(), "http: request body too large") {
			http.Error(w, "Payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}

	var payload GrafanaWebhookPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		http.Error(w, "Invalid JSON payload", http.StatusBadRequest)
		return
	}

	response := h.processAlerts(ctx, payload, entrypoints)

	h.metrics.RecordWebhook(ctx, payload.OrgID, response.Status, response.AlertsReceived, response.WorkflowsStarted)

	w.Header().Set("Content-Type", "application/json")
	if len(response.Errors) > 0 {
		w.WriteHeader(http.StatusMultiStatus)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	json.NewEncoder(w).Encode(response)
}

func (h *webhookHandler) authenticateEntrypoints(ctx context.Context, requestToken string) ([]authorizedEntrypoint, error) {
	if strings.TrimSpace(requestToken) == "" {
		return nil, nil
	}

	entrypoints, err := h.m.store.GetLatestEntrypoints(ctx, scriptrt.EntrypointTypeOnGrafanaAlert)
	if err != nil {
		return nil, fmt.Errorf("get Grafana alert entrypoints: %w", err)
	}

	authorized := make([]authorizedEntrypoint, 0, len(entrypoints))
	for _, entrypoint := range entrypoints {
		opts, err := scriptrt.GetEntrypointOpt[onAlertOpts](entrypoint, "opts")
		if err != nil {
			return nil, fmt.Errorf("get options for entrypoint %s: %w", entrypoint.Name(), err)
		}
		if webhookTokensMatch(opts.WebhookToken, requestToken) {
			authorized = append(authorized, authorizedEntrypoint{
				entrypoint: entrypoint,
				opts:       opts,
			})
		}
	}

	return authorized, nil
}

func (h *webhookHandler) processAlerts(ctx context.Context, payload GrafanaWebhookPayload, entrypoints []authorizedEntrypoint) *WebhookResponse {
	response := &WebhookResponse{
		Status:         "ok",
		AlertsReceived: len(payload.Alerts),
		Errors:         []string{},
	}

	for _, grafanaAlert := range payload.Alerts {
		alert := NewAlertFromGrafanaAlert(grafanaAlert)

		for _, authorized := range entrypoints {
			e := authorized.entrypoint
			opts := authorized.opts

			if !matchesFilter(opts, alert) {
				continue
			}

			wfArgs := e.Args()
			wfArgs["alert"] = alert

			wfID := GetOnAlertWorkflowID(e.ScriptName(), e.Name(), alert.Fingerprint)

			if _, err := h.m.executeWorkflow(ctx, core.WorkflowExecutionRequest{
				TaskQueue:    h.m.taskQueue,
				ScriptName:   e.ScriptName(),
				WorkflowName: e.WorkflowName(),
				WorkflowID:   wfID,
				Args:         wfArgs,
			}); err != nil {
				response.Errors = append(response.Errors, fmt.Sprintf("failed to start workflow for %s: %v", e.Name(), err))
				continue
			}

			response.WorkflowsStarted++
		}
	}

	if len(response.Errors) > 0 {
		response.Status = "partial"
	}

	return response
}

func webhookTokensMatch(configuredToken, requestToken string) bool {
	return strings.TrimSpace(configuredToken) != "" &&
		strings.TrimSpace(requestToken) != "" &&
		subtle.ConstantTimeCompare([]byte(configuredToken), []byte(requestToken)) == 1
}
