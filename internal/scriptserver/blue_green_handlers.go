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
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

// @Summary Update Version Percentage
// @Description Updates the traffic percentage for a version
// @Tags scripts
// @Param id path string true "Script ID"
// @Param percentage formData int true "Percentage"
// @Param designation formData string true "Designation (stable or latest)"
// @Success 303 {string} string "See Other"
// @Failure 400 {string} string "Bad Request"
// @Router /api/v1/script/version/{id}/update-percentage [post]
func (ss *ScriptServer) updateVersionPercentage(w http.ResponseWriter, r *http.Request) {
	var err error
	scriptIDStr := r.PathValue("id")
	if scriptIDStr == "" {
		http.Error(w, "must provide script ID", http.StatusBadRequest)
		return
	}

	scriptID, err := uuid.Parse(scriptIDStr)
	if err != nil {
		http.Error(w, "invalid script ID", http.StatusBadRequest)
		return
	}

	percentage := r.FormValue("percentage")
	percentageInt, err := strconv.Atoi(percentage)
	if err != nil {
		http.Error(w, fmt.Sprintf("invalid percentage: %v", err), http.StatusBadRequest)
		return
	}

	designation := store.ScriptVersionDesignation(r.FormValue("designation"))
	if designation != store.ScriptVersionDesignationLatest && designation != store.ScriptVersionDesignationStable {
		http.Error(w, fmt.Sprintf("invalid designation: %s (must be %s or %s)", designation, store.ScriptVersionDesignationStable, store.ScriptVersionDesignationLatest), http.StatusBadRequest)
		return
	}

	// Get script for redirect
	script, err := ss.m.Store.GetScript(r.Context(), scriptID)
	if err != nil {
		http.Error(w, "script not found", http.StatusNotFound)
		return
	}

	// Prevent setting the latest version to less than 100% as Blue Deployment
	if designation == store.ScriptVersionDesignationStable && percentageInt != 100 {
		latestVersion, latestErr := ss.m.Store.GetLatestVersionOfScript(r.Context(), script.Name)
		if latestErr != nil {
			http.Error(w, fmt.Sprintf("failed to get latest version: %v", latestErr), http.StatusInternalServerError)
			return
		}
		if latestVersion != nil && latestVersion.ID == scriptID {
			http.Error(w, "latest version can only be set as Blue Deployment at 100%", http.StatusBadRequest)
			return
		}
	}

	// Update percentage
	err = ss.m.Store.UpdateVersionTrafficPercentage(r.Context(), scriptID, designation, percentageInt, router.UserFromRequest(r))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrTrafficPolicyConflict) {
			status = http.StatusConflict
		}
		http.Error(w, fmt.Sprintf("failed to update percentage: %v", err), status)
		return
	}

	// Redirect back to origin
	origin := r.Header.Get("Referer")
	if origin == "" {
		origin = fmt.Sprintf("/script/%s/%s", script.Name, scriptID)
	}
	http.Redirect(w, r, origin, http.StatusSeeOther)
}

func (ss *ScriptServer) clearStableDesignation(w http.ResponseWriter, r *http.Request) {
	scriptName := r.PathValue("name")
	if scriptName == "" {
		http.Error(w, "must provide script name", http.StatusBadRequest)
		return
	}

	err := ss.m.Store.ClearStableDesignation(r.Context(), scriptName, router.UserFromRequest(r))
	if err != nil {
		http.Error(w, fmt.Sprintf("failed to clear stable designation: %v", err), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}
