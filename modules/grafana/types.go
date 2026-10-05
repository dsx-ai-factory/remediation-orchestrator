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
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// GrafanaWebhookPayload represents the full webhook payload from Grafana alerting.
type GrafanaWebhookPayload struct {
	Receiver          string            `json:"receiver"`
	Status            string            `json:"status"`
	Alerts            []GrafanaAlert    `json:"alerts"`
	GroupLabels       map[string]string `json:"groupLabels"`
	CommonLabels      map[string]string `json:"commonLabels"`
	CommonAnnotations map[string]string `json:"commonAnnotations"`
	ExternalURL       string            `json:"externalURL"`
	Version           string            `json:"version"`
	GroupKey          string            `json:"groupKey"`
	TruncatedAlerts   int               `json:"truncatedAlerts"`
	OrgID             int64             `json:"orgId"`
	Title             string            `json:"title"`
	State             string            `json:"state"`
	Message           string            `json:"message"`
}

// GrafanaAlert represents an individual alert in the Grafana webhook payload.
type GrafanaAlert struct {
	Status       string            `json:"status"`
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"`
	Values       map[string]any    `json:"values"`
	GeneratorURL string            `json:"generatorURL"`
	Fingerprint  string            `json:"fingerprint"`
	SilenceURL   string            `json:"silenceURL"`
	DashboardURL string            `json:"dashboardURL"`
	PanelURL     string            `json:"panelURL"`
	ImageURL     string            `json:"imageURL"`
}

// Alert is the Starlark-exposed type passed to workflows.
type Alert struct {
	Status       string
	AlertName    string
	Severity     string
	Labels       map[string]string
	Annotations  map[string]string
	StartsAt     time.Time
	EndsAt       time.Time
	Values       map[string]any
	Fingerprint  string
	GeneratorURL string
	SilenceURL   string
	DashboardURL string
	PanelURL     string
	ImageURL     string
}

// Attrs returns the Starlark attributes for the Alert type.
func (a *Alert) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"status":        scriptrt.MakeStarValue("the alert status (firing/resolved)", a.Status),
		"alert_name":    scriptrt.MakeStarValue("the alert name from labels", a.AlertName),
		"severity":      scriptrt.MakeStarValue("the severity from labels", a.Severity),
		"labels":        scriptrt.MakeStarValue("all alert labels", a.Labels),
		"annotations":   scriptrt.MakeStarValue("all alert annotations", a.Annotations),
		"starts_at":     scriptrt.MakeStarValue("when the alert started", a.StartsAt.Format(time.RFC3339)),
		"ends_at":       scriptrt.MakeStarValue("when the alert ended", a.EndsAt.Format(time.RFC3339)),
		"values":        scriptrt.MakeStarValue("evaluated values from the alert", a.Values),
		"fingerprint":   scriptrt.MakeStarValue("unique alert fingerprint", a.Fingerprint),
		"generator_url": scriptrt.MakeStarValue("URL to the alerting rule", a.GeneratorURL),
		"silence_url":   scriptrt.MakeStarValue("URL to silence the alert", a.SilenceURL),
		"dashboard_url": scriptrt.MakeStarValue("URL to the related dashboard", a.DashboardURL),
		"panel_url":     scriptrt.MakeStarValue("URL to the related panel", a.PanelURL),
		"image_url":     scriptrt.MakeStarValue("URL to the alert image", a.ImageURL),
	}
}

// NewAlertFromGrafanaAlert creates an Alert from a GrafanaAlert.
func NewAlertFromGrafanaAlert(ga GrafanaAlert) *Alert {
	return &Alert{
		Status:       ga.Status,
		AlertName:    ga.Labels["alertname"],
		Severity:     ga.Labels["severity"],
		Labels:       ga.Labels,
		Annotations:  ga.Annotations,
		StartsAt:     ga.StartsAt,
		EndsAt:       ga.EndsAt,
		Values:       ga.Values,
		Fingerprint:  ga.Fingerprint,
		GeneratorURL: ga.GeneratorURL,
		SilenceURL:   ga.SilenceURL,
		DashboardURL: ga.DashboardURL,
		PanelURL:     ga.PanelURL,
		ImageURL:     ga.ImageURL,
	}
}

// onAlertOpts holds the filter options stored with an on_alert entrypoint.
type onAlertOpts struct {
	AlertName    string            `json:"alert_name"`
	Severity     string            `json:"severity"`
	Labels       map[string]string `json:"labels"`
	Status       string            `json:"status"`
	WebhookToken string            `json:"webhook_token"`
}
