// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
		ss.logger.Error("failed to build explorer shell", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to build explorer shell")
		return
	}

	if r.Header.Get("HX-Request") != "" {
		err := htmlutil.RenderPartialTemplateWithFuncs(
			r.Context(), templateFS, "templates/script_explorer.html",
			"explorer_content", w, data, nil,
		)
		if err != nil {
			ss.logger.Error("failed to render partial template", "error", err)
			htmlutil.WriteInternalServerError(w, r, "Failed to render partial template")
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
		ss.logger.Error("failed to get scripts", "error", err, "scriptName", scriptName)
		htmlutil.WriteInternalServerError(w, r, "Failed to get scripts")
		return
	}

	if len(scripts) == 0 {
		redirectScriptPage(w, r, "/script?script_not_found=1")
		return
	}

	slices.Reverse(scripts)

	templateVersions, err := scriptsToTemplateVersions(r.Context(), ss.m.Store, scripts)
	if err != nil {
		ss.logger.Error("failed to get template versions", "error", err, "scriptName", scriptName)
		htmlutil.WriteInternalServerError(w, r, "Failed to get template versions")
		return
	}

	// For HTMX requests, return the entire explorer content
	if r.Header.Get("HX-Request") != "" {
		// Need to get all scripts for the left panel
		scriptNames, namesErr := ss.m.Store.GetAllScriptNames(r.Context())
		if namesErr != nil {
			ss.logger.Error("failed to get all script names", "error", namesErr)
			htmlutil.WriteInternalServerError(w, r, "Failed to get all script names")
			return
		}

		allScripts, scriptsErr := getLatestScriptFromStore(r.Context(), ss.m.Store, scriptNames)
		if scriptsErr != nil {
			ss.logger.Error("failed to get latest script from store", "error", scriptsErr, "scriptName", scriptName)
			htmlutil.WriteInternalServerError(w, r, "Failed to get latest script from store")
			return
		}

		allTemplateScripts, templatesErr := scriptsToTemplateScripts(allScripts)
		if templatesErr != nil {
			ss.logger.Error("failed to convert scripts to template scripts", "error", templatesErr, "scriptName", scriptName)
			htmlutil.WriteInternalServerError(w, r, "Failed to convert scripts to template scripts")
			return
		}

		// Get the latest version details
		latestVersion, getScriptErr := ss.m.Store.GetScript(r.Context(), scripts[0].ID)
		if getScriptErr != nil {
			ss.logger.Error("failed to get latest version details", "error", getScriptErr, "scriptName", scriptName)
			htmlutil.WriteInternalServerError(w, r, "Failed to get latest version details")
			return
		}
		contentsJSON, jsonErr := json.Marshal(latestVersion.Contents)
		if jsonErr != nil {
			ss.logger.Error("failed to marshal latest version contents", "error", jsonErr, "scriptName", scriptName)
			htmlutil.WriteInternalServerError(w, r, "Failed to marshal latest version contents")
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
			ss.logger.Error("failed to render partial template", "error", err)
			htmlutil.WriteInternalServerError(w, r, "Failed to render partial template")
		}
		return
	}

	// For non-HTMX requests, render shell with server-rendered scripts list
	data, buildErr := ss.buildExplorerShell(r.Context(), scriptName)
	if buildErr != nil {
		ss.logger.ErrorContext(r.Context(), "failed to build explorer shell", "error", buildErr, "scriptName", scriptName)
		htmlutil.WriteInternalServerError(w, r, "Failed to load scripts")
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
			ss.logger.Error("failed to get script", "error", err, "scriptName", scriptName, "scriptID", scriptIDStr)
			htmlutil.WriteInternalServerError(w, r, "Failed to get script")
		}
		return
	}

	// For HTMX requests, return the versions and code content
	if r.Header.Get("HX-Request") != "" {
		// Get all versions for this script
		versions, partialsErr := ss.m.Store.GetAllScripts(r.Context(), scriptName)
		if partialsErr != nil {
			ss.logger.Error("failed to get all scripts", "error", partialsErr, "scriptName", scriptName)
			htmlutil.WriteInternalServerError(w, r, "Failed to get all scripts")
			return
		}
		slices.Reverse(versions)

		templateVersions, partialsErr := scriptsToTemplateVersions(r.Context(), ss.m.Store, versions)
		if partialsErr != nil {
			ss.logger.Error("failed to convert scripts to template versions", "error", partialsErr, "scriptName", scriptName)
			htmlutil.WriteInternalServerError(w, r, "Failed to convert scripts to template versions")
			return
		}

		// JSON encode the script contents for safe JavaScript embedding
		contentsJSON, partialsErr := json.Marshal(script.Contents)
		if partialsErr != nil {
			ss.logger.Error("failed to marshal script contents", "error", partialsErr, "scriptName", scriptName)
			htmlutil.WriteInternalServerError(w, r, "Failed to marshal script contents")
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
			ss.logger.Error("failed to render partial template", "error", partialsErr, "scriptName", scriptName)
			htmlutil.WriteInternalServerError(w, r, "Failed to render partial template")
		}
		return
	}

	// For non-HTMX requests, render shell with server-rendered scripts list
	data, buildErr := ss.buildExplorerShell(r.Context(), scriptName)
	if buildErr != nil {
		ss.logger.Error("failed to build explorer shell", "error", buildErr, "scriptName", scriptName)
		htmlutil.WriteInternalServerError(w, r, "Failed to build explorer shell")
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
