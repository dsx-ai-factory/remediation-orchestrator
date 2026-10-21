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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

// scriptExplorerData represents the unified data structure for the script explorer
type scriptExplorerData struct {
	Title              string           `json:"title"`
	ContentLayoutType  string           `json:"-"` // "None" so layout does not wrap in main+h1
	Scripts            []templateScript `json:"scripts"`
	SelectedScript     string           `json:"selected_script"`
	Versions           []templateScript `json:"versions"`
	SelectedVersion    string           `json:"selected_version"`
	LatestVersionID    string           `json:"latest_version_id"`
	Script             *scriptrt.Script `json:"script,omitempty"`
	ScriptContentsJSON template.JS      `json:"-"` // For safe JavaScript embedding
	HasStableVersion   bool             `json:"has_stable_version"`
}

func versionsHaveStable(versions []templateScript) bool {
	for _, v := range versions {
		if v.Designation == "stable" {
			return true
		}
	}
	return false
}

func (d scriptExplorerData) PageTitle() string { return d.Title }

// buildExplorerShell returns a scriptExplorerData with the scripts list populated
// and optional SelectedScript set. Versions and content are loaded client-side.
func (ss *ScriptServer) buildExplorerShell(ctx context.Context, selectedScript string) (scriptExplorerData, error) {
	scriptNames, err := ss.m.Store.GetAllScriptNames(ctx)
	if err != nil {
		return scriptExplorerData{}, fmt.Errorf("failed to get script names: %w", err)
	}

	scripts, err := getLatestScriptFromStore(ctx, ss.m.Store, scriptNames)
	if err != nil {
		return scriptExplorerData{}, err
	}

	templateScripts, err := scriptsToTemplateScripts(scripts)
	if err != nil {
		return scriptExplorerData{}, err
	}

	return scriptExplorerData{
		Title:             "Script Explorer",
		ContentLayoutType: "None",
		Scripts:           templateScripts,
		SelectedScript:    selectedScript,
	}, nil
}

func (ss *ScriptServer) getScripts(w http.ResponseWriter, r *http.Request) {
	data, err := ss.buildExplorerShell(r.Context(), "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if r.Header.Get("HX-Request") != "" {
		err := htmlutil.RenderPartialTemplateWithFuncs(
			r.Context(), templateFS, "templates/script_explorer.html",
			"explorer_content", w, data, nil,
		)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	htmlutil.RenderTemplate(r.Context(), templateFS, "templates/script_explorer.html", w, data)
}

func getLatestScriptFromStore(ctx context.Context, store store.Store, scriptNames []string) ([]*scriptrt.Script, error) {
	scripts := []*scriptrt.Script{}
	for _, scriptName := range scriptNames {
		script, err := store.GetLatestVersionOfScript(ctx, scriptName)
		if err != nil {
			return nil, fmt.Errorf("failed to get script %s: %w", scriptName, err)
		}
		scripts = append(scripts, script)
	}
	return scripts, nil
}

func (ss *ScriptServer) getScriptVersions(w http.ResponseWriter, r *http.Request) {
	scriptName := r.PathValue("name")
	if scriptName == "" {
		http.Error(w, "must provide filename", http.StatusBadRequest)
		return
	}

	scripts, err := ss.m.Store.GetAllScripts(r.Context(), scriptName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if len(scripts) == 0 {
		redirectScriptPage(w, r, "/script?script_not_found=1")
		return
	}

	slices.Reverse(scripts)

	templateVersions, err := scriptsToTemplateVersions(r.Context(), ss.m.Store, scripts)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// For HTMX requests, return the entire explorer content
	if r.Header.Get("HX-Request") != "" {
		// Need to get all scripts for the left panel
		scriptNames, namesErr := ss.m.Store.GetAllScriptNames(r.Context())
		if namesErr != nil {
			http.Error(w, namesErr.Error(), http.StatusInternalServerError)
			return
		}

		allScripts, scriptsErr := getLatestScriptFromStore(r.Context(), ss.m.Store, scriptNames)
		if scriptsErr != nil {
			http.Error(w, scriptsErr.Error(), http.StatusInternalServerError)
			return
		}

		allTemplateScripts, templatesErr := scriptsToTemplateScripts(allScripts)
		if templatesErr != nil {
			http.Error(w, templatesErr.Error(), http.StatusInternalServerError)
			return
		}

		// Get the latest version details
		latestVersion, getScriptErr := ss.m.Store.GetScript(r.Context(), scripts[0].ID)
		if getScriptErr != nil {
			http.Error(w, getScriptErr.Error(), http.StatusInternalServerError)
			return
		}
		contentsJSON, jsonErr := json.Marshal(latestVersion.Contents)
		if jsonErr != nil {
			http.Error(w, jsonErr.Error(), http.StatusInternalServerError)
			return
		}

		data := scriptExplorerData{
			Scripts:            allTemplateScripts,
			SelectedScript:     scriptName,
			Versions:           templateVersions,
			SelectedVersion:    latestVersion.ID.String(),
			LatestVersionID:    latestVersion.ID.String(),
			Script:             latestVersion,
			ScriptContentsJSON: template.JS(contentsJSON),
			ContentLayoutType:  "None",
			HasStableVersion:   versionsHaveStable(templateVersions),
		}

		// Return the entire explorer content
		err = htmlutil.RenderPartialTemplateWithFuncs(
			r.Context(), templateFS, "templates/script_explorer.html",
			"explorer_content", w, data, nil,
		)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	// For non-HTMX requests, render shell with server-rendered scripts list
	data, buildErr := ss.buildExplorerShell(r.Context(), scriptName)
	if buildErr != nil {
		http.Error(w, buildErr.Error(), http.StatusInternalServerError)
		return
	}
	htmlutil.RenderTemplate(r.Context(), templateFS, "templates/script_explorer.html", w, data)
}

func (ss *ScriptServer) getScriptByVersion(w http.ResponseWriter, r *http.Request) {
	scriptName := r.PathValue("name")
	scriptIDStr := r.PathValue("id")
	if scriptIDStr == "" {
		http.Error(w, "must provide script ID", http.StatusBadRequest)
		return
	}

	scriptID, err := uuid.Parse(scriptIDStr)
	if err != nil {
		http.Error(w, fmt.Sprintf("script ID is not a valid UUID: %v", err), http.StatusBadRequest)
		return
	}

	script, err := ss.m.Store.GetScript(r.Context(), scriptID)
	if err != nil {
		if errors.Is(err, store.ErrRowNotFound) {
			// Tenant switches preserve version IDs, but the destination may only have other versions of the same script.
			redirectScriptPage(w, r, "/script/"+url.PathEscape(scriptName))
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	// For HTMX requests, return the versions and code content
	if r.Header.Get("HX-Request") != "" {
		// Get all versions for this script
		versions, partialsErr := ss.m.Store.GetAllScripts(r.Context(), scriptName)
		if partialsErr != nil {
			http.Error(w, partialsErr.Error(), http.StatusInternalServerError)
			return
		}
		slices.Reverse(versions)

		templateVersions, partialsErr := scriptsToTemplateVersions(r.Context(), ss.m.Store, versions)
		if partialsErr != nil {
			http.Error(w, partialsErr.Error(), http.StatusInternalServerError)
			return
		}

		// JSON encode the script contents for safe JavaScript embedding
		contentsJSON, partialsErr := json.Marshal(script.Contents)
		if partialsErr != nil {
			http.Error(w, partialsErr.Error(), http.StatusInternalServerError)
			return
		}

		data := scriptExplorerData{
			Script:             script,
			SelectedScript:     scriptName,
			Versions:           templateVersions,
			SelectedVersion:    scriptIDStr,
			LatestVersionID:    versions[0].ID.String(),
			ScriptContentsJSON: template.JS(contentsJSON),
			ContentLayoutType:  "None",
			HasStableVersion:   versionsHaveStable(templateVersions),
		}

		partialsErr = htmlutil.RenderPartialTemplateWithFuncs(
			r.Context(), templateFS, "templates/script_explorer.html",
			"script_main_content", w, data, nil,
		)
		if partialsErr != nil {
			http.Error(w, partialsErr.Error(), http.StatusInternalServerError)
		}
		return
	}

	// For non-HTMX requests, render shell with server-rendered scripts list
	data, buildErr := ss.buildExplorerShell(r.Context(), scriptName)
	if buildErr != nil {
		http.Error(w, buildErr.Error(), http.StatusInternalServerError)
		return
	}
	htmlutil.RenderTemplate(r.Context(), templateFS, "templates/script_explorer.html", w, data)
}

func redirectScriptPage(w http.ResponseWriter, r *http.Request, target string) {
	if r.Header.Get("HX-Request") != "" {
		router.HXRedirect(w, r, target)
		return
	}
	router.TenantRedirectHandler(target).ServeHTTP(w, router.RequestWithTenantQuery(r))
}
