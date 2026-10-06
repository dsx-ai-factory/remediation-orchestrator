// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

// scriptListEntry is the JSON shape for one script in the list (no contents).
type scriptListEntry struct {
	Name      string    `json:"name"`
	CreatedAt string    `json:"created_at"`
	ID        uuid.UUID `json:"id"`
}

// versionListEntry is the JSON shape for one version in the list (no contents).
type versionListEntry struct {
	ID                  uuid.UUID `json:"id"`
	Name                string    `json:"name"`
	CreatedAt           string    `json:"created_at"`
	CreatedBy           string    `json:"created_by"`
	ContentsSHA256      string    `json:"contents_sha256"`
	Tags                []string  `json:"tags"`
	Designation         string    `json:"designation"`
	TrafficPercentage   int       `json:"traffic_percentage"`
	ActiveWorkflowCount int       `json:"active_workflow_count"`
}

func (ss *ScriptServer) getScriptsListAPI(w http.ResponseWriter, r *http.Request) {
	scriptNames, err := ss.m.Store.GetAllScriptNames(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	scripts, err := getLatestScriptFromStore(r.Context(), ss.m.Store, scriptNames)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	entries := make([]scriptListEntry, 0, len(scripts))
	for _, s := range scripts {
		entries = append(entries, scriptListEntry{
			Name:      s.Name,
			CreatedAt: s.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
			ID:        s.ID,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(entries); err != nil {
		ss.logger.Error("Failed to encode scripts list", "error", err)
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
	}
}

func (ss *ScriptServer) getScriptVersionsAPI(w http.ResponseWriter, r *http.Request) {
	scriptName := r.PathValue("name")
	if scriptName == "" {
		http.Error(w, "must provide script name", http.StatusBadRequest)
		return
	}

	scripts, err := ss.m.Store.GetAllScripts(r.Context(), scriptName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if len(scripts) == 0 {
		w.Header().Set("Content-Type", "application/json")
		if encErr := json.NewEncoder(w).Encode([]versionListEntry{}); encErr != nil {
			ss.logger.Error("Failed to encode empty versions list", "error", encErr)
			http.Error(w, "Failed to encode response", http.StatusInternalServerError)
		}
		return
	}

	slices.Reverse(scripts)

	versions, err := scriptsToTemplateVersions(r.Context(), ss.m.Store, scripts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	entries := make([]versionListEntry, 0, len(versions))
	for _, v := range versions {
		entries = append(entries, versionListEntry{
			ID:                  v.ID,
			Name:                v.Name,
			CreatedAt:           v.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
			CreatedBy:           v.CreatedBy,
			ContentsSHA256:      v.ContentsSHA256,
			Tags:                v.Tags,
			Designation:         v.Designation,
			TrafficPercentage:   v.TrafficPercentage,
			ActiveWorkflowCount: v.ActiveWorkflowCount,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(entries); err != nil {
		ss.logger.Error("Failed to encode versions list", "error", err)
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
	}
}

// getScriptByVersionIDAPI returns the full script (including Contents) for the given version ID.
func (ss *ScriptServer) getScriptByVersionIDAPI(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	if idStr == "" {
		http.Error(w, "must provide version id", http.StatusBadRequest)
		return
	}

	scriptID, err := uuid.Parse(idStr)
	if err != nil {
		http.Error(w, "invalid version id", http.StatusBadRequest)
		return
	}

	script, err := ss.m.Store.GetScript(r.Context(), scriptID)
	if err != nil {
		if errors.Is(err, store.ErrRowNotFound) {
			http.Error(w, "script not found", http.StatusNotFound)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(script); err != nil {
		ss.logger.Error("Failed to encode script", "error", err)
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
	}
}
