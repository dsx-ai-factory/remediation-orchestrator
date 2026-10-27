// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

const maxPipelineNotificationActionRequestBytes = 16 << 10 // 16KB

func (m *Module) handleDismissPipelineNotification(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	identity, ok := decodePipelineNotificationIdentity(w, r)
	if !ok {
		return
	}

	if err := dismissPipelineNotification(ctx, m.pool, identity, router.UserFromRequest(r)); err != nil {
		if errors.Is(err, errPipelineNotificationNotFound) {
			http.Error(w, "notification not found", http.StatusNotFound)
			return
		}
		slog.ErrorContext(ctx, "failed to dismiss pipeline notification", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleReopenPipelineNotification(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	identity, ok := decodePipelineNotificationIdentity(w, r)
	if !ok {
		return
	}

	if err := reopenPipelineNotification(ctx, m.pool, identity); err != nil {
		if errors.Is(err, errPipelineNotificationNotFound) {
			http.Error(w, "notification not found", http.StatusNotFound)
			return
		}
		slog.ErrorContext(ctx, "failed to reopen pipeline notification", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodePipelineNotificationIdentity(w http.ResponseWriter, r *http.Request) (pipelineNotificationIdentity, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPipelineNotificationActionRequestBytes)

	var identity pipelineNotificationIdentity
	if err := json.NewDecoder(r.Body).Decode(&identity); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return pipelineNotificationIdentity{}, false
	}
	if strings.TrimSpace(identity.Channel) == "" ||
		strings.TrimSpace(identity.ScriptName) == "" ||
		strings.TrimSpace(identity.EntrypointName) == "" ||
		strings.TrimSpace(identity.NotificationKey) == "" {
		http.Error(w, "notification identity is required", http.StatusBadRequest)
		return pipelineNotificationIdentity{}, false
	}
	return identity, true
}
