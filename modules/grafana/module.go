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
	"fmt"
	"log/slog"
	"strings"

	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/wfutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
)

type module struct {
	store           store.Store
	taskQueue       string
	executeWorkflow func(context.Context, core.WorkflowExecutionRequest) (client.WorkflowRun, error)
	cfg             *ModuleConfig
}

// NewModule creates a new Grafana module.
func NewModule(mc *ModuleConfig, s store.Store, taskQueue string, executeWorkflow func(context.Context, core.WorkflowExecutionRequest) (client.WorkflowRun, error)) (*module, error) {
	if err := mc.Validate(); err != nil {
		return nil, fmt.Errorf("invalid grafana config: %w", err)
	}

	return &module{
		store:           s,
		taskQueue:       taskQueue,
		executeWorkflow: executeWorkflow,
		cfg:             mc,
	}, nil
}

func (m *module) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	// Public route: Grafana authenticates via its own per-handler webhook bearer
	// token (see webhookHandler.authenticateEntrypoints), not via RBAC scopes.
	mux.HandlePublicFunc("POST "+m.cfg.GetWebhookPath(), newWebhookHandler(m).ServeHTTP)
}

func (m *module) Doc() string {
	return `Receive Grafana alerts and trigger workflows.

Usage:
  1. Register a handler with grafana.on_alert():

     def handle_alert(alert):
         print("Alert: %s (%s)" % (alert.alert_name, alert.status))

     grafana.on_alert("my_handler", register_workflow(handle_alert), "your-secret-token")

  2. Configure a Contact Point in Grafana:
     - Go to Alerting > Contact points > New contact point
     - Select "Webhook" as the integration type
     - Set URL to: https://<maestro-host>/api/v1/grafana/webhook
     - Add HTTP header: Authorization = Bearer your-secret-token
     - Save the contact point

  3. Create a Notification Policy to route alerts to your contact point

The webhook_token authenticates requests. Each on_alert handler can have its own
token, allowing different teams to use separate credentials. Requests without a
matching token receive 401 Unauthorized.

Optional filters (alert_name, severity, labels, status) control which alerts
trigger each handler. Multiple handlers can respond to the same alert if their
filters match.`
}

func (m *module) StarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A Grafana alert object.", &Alert{}),
	}
}

func (m *module) ToStarDict(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{
		"on_alert": scriptrt.MakeStarFn(
			"Register a workflow to trigger when a Grafana alert is received. Cannot be called from within a Temporal workflow.",
			[]scriptrt.Param{
				{Name: "name", Doc: "A unique name for this on_alert entrypoint. This will be used in the workflow ID."},
				{Name: "workflow", Doc: "The workflow object to trigger."},
				{Name: "webhook_token", Doc: "Authentication token for this entrypoint. Webhook requests must include 'Authorization: Bearer <token>' header matching this value."},
				{Name: "alert_name", Doc: "Filter by alert name (alertname label). Empty matches all.", Optional: true, Default: ""},
				{Name: "severity", Doc: "Filter by severity label. Empty matches all.", Optional: true, Default: ""},
				{Name: "labels", Doc: "Filter by label key-value pairs. All must match.", Optional: true, Default: map[string]any{}},
				{Name: "status", Doc: "Filter by status ('firing' or 'resolved'). Empty matches all.", Optional: true, Default: ""},
				{Name: "args", Doc: "Additional arguments to pass to the workflow.", Optional: true, Default: map[string]any{}},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread,
				name string,
				wf *workflows.Workflow,
				webhookToken string,
				alertName string,
				severity string,
				labels map[string]any,
				status string,
				args map[string]any,
			) error {
				if _, ok := scriptrt.TemporalWorkflowContextFromThread(t); ok {
					return fmt.Errorf("cannot call on_alert in a temporal workflow")
				}
				if strings.TrimSpace(webhookToken) == "" {
					return fmt.Errorf("webhook_token must not be empty")
				}

				// Convert labels from map[string]any to map[string]string
				labelsStr := make(map[string]string)
				for k, v := range wfutil.Iterate(labels) {
					if s, ok := v.(string); ok {
						labelsStr[k] = s
					} else {
						return fmt.Errorf("label value for key %q must be a string", k)
					}
				}

				opts := map[string]any{
					"opts": onAlertOpts{
						AlertName:    alertName,
						Severity:     severity,
						Labels:       labelsStr,
						Status:       status,
						WebhookToken: webhookToken,
					},
				}

				return core.RegisterEntrypoint(s, wf.Spec, name, scriptrt.EntrypointTypeOnGrafanaAlert, args, opts)
			},
			scriptrt.AllowDuringValidation(),
		),
	}
}
