// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package registry

import (
	"embed"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/htmlutil"
)

//go:embed templates/*.html
var templatesFS embed.FS

// RegisterRoutes registers HTTP routes for the artifact registry.
func RegisterRoutes(m *authz.AuthorizedMux) {
	m.HandleFunc("GET /artifacts/", rbac.ScopeArtifactRead, ListArtifacts)
	m.HandleFunc("GET /artifacts/download/{artifact}", rbac.ScopeArtifactRead, DownloadArtifact)
}

// PlatformArtifact represents an artifact for a specific platform
type PlatformArtifact struct {
	Platform      string
	Size          int64
	Checksum      string
	ShortChecksum string
}

// ArtifactGroup groups platforms for a single base artifact
type ArtifactGroup struct {
	BaseName  string
	Platforms []PlatformArtifact
}

// ArtifactsListingData contains data for the artifacts listing template
type ArtifactsListingData struct {
	Title          string
	ArtifactGroups []ArtifactGroup
	Platforms      []string
	TotalCount     int
	TotalSize      int64
}

func (d ArtifactsListingData) PageTitle() string { return d.Title }

// ListArtifacts serves the artifacts listing page
func ListArtifacts(w http.ResponseWriter, r *http.Request) {
	if Default == nil {
		http.Error(w, "Artifact registry not initialized", http.StatusInternalServerError)
		return
	}

	var totalSize int64
	var totalCount int

	// Collect all platforms
	platformSet := make(map[string]bool)
	baseNames := Default.ListBinaries()

	for _, baseName := range baseNames {
		platforms, err := Default.ListPlatforms(baseName)
		if err != nil {
			continue
		}
		for _, p := range platforms {
			platformSet[p] = true
		}
	}

	var platforms []string
	for p := range platformSet {
		platforms = append(platforms, p)
	}
	sort.Strings(platforms)

	// Build groups
	var groups []ArtifactGroup
	for _, baseName := range baseNames {
		var pbs []PlatformArtifact
		for _, platform := range platforms {
			absPath, checksum, err := Default.GetBinary(baseName, platform)
			if err != nil {
				// Artifact not available for this platform
				continue
			}

			info, err := os.Stat(absPath)
			if err != nil {
				http.Error(w, fmt.Sprintf("Failed to stat artifact %s: %v", baseName+"_"+platform, err), http.StatusInternalServerError)
				return
			}

			short := checksum
			if len(checksum) > 8 {
				short = checksum[:8]
			}

			pbs = append(pbs, PlatformArtifact{
				Platform:      platform,
				Size:          info.Size(),
				Checksum:      checksum,
				ShortChecksum: short,
			})

			totalSize += info.Size()
			totalCount++
		}

		if len(pbs) > 0 {
			groups = append(groups, ArtifactGroup{
				BaseName:  baseName,
				Platforms: pbs,
			})
		}
	}

	htmlutil.RenderTemplateWithFuncs(r.Context(), templatesFS, "templates/artifacts_list.html", w, ArtifactsListingData{
		Title:          "Host Artifacts",
		ArtifactGroups: groups,
		Platforms:      platforms,
		TotalCount:     totalCount,
		TotalSize:      totalSize,
	}, nil)
}

// DownloadArtifact serves an artifact file for download
func DownloadArtifact(w http.ResponseWriter, r *http.Request) {
	if Default == nil {
		http.Error(w, "Artifact registry not initialized", http.StatusInternalServerError)
		return
	}

	artifactName := r.PathValue("artifact")
	if artifactName == "" {
		http.Error(w, "Artifact name required", http.StatusBadRequest)
		return
	}

	artifactName = filepath.Base(artifactName)

	baseName, platform := parseNameAndPlatform(artifactName)

	absPath, _, err := Default.GetBinary(baseName, platform)
	if err != nil {
		http.Error(w, "Artifact not found", http.StatusNotFound)
		return
	}

	file, err := os.Open(absPath)
	if err != nil {
		http.Error(w, "Failed to open artifact", http.StatusInternalServerError)
		return
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		http.Error(w, "Failed to stat artifact", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+artifactName+"\"")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", info.Size()))

	http.ServeContent(w, r, artifactName, info.ModTime(), file)
}
