// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package staticfiles

import (
	"encoding/json"
	"fmt"
	"io/fs"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/staticurl"
)

// ManifestChunk represents a single entry in Vite's .vite/manifest.json.
type ManifestChunk struct {
	File           string   `json:"file"`
	Src            string   `json:"src,omitempty"`
	CSS            []string `json:"css,omitempty"`
	IsEntry        bool     `json:"isEntry,omitempty"`
	IsDynamicEntry bool     `json:"isDynamicEntry,omitempty"`
	Imports        []string `json:"imports,omitempty"`
	DynamicImports []string `json:"dynamicImports,omitempty"`
}

// ViteManifest maps source paths to their built output chunks.
type ViteManifest map[string]ManifestChunk

// viteManifestLookup implements staticurl.ManifestLookup using Vite's manifest.
type viteManifestLookup struct {
	// outputFiles maps logical input names to output file paths.
	outputFiles map[string]string
	// styleFiles maps logical input names to the stylesheets their chunk
	// graph pulls in.
	styleFiles map[string][]string
}

// ParseManifest reads and parses a Vite manifest from the given filesystem.
func ParseManifest(fsys fs.FS, path string) (ViteManifest, error) {
	data, err := fs.ReadFile(fsys, path)
	if err != nil {
		return nil, fmt.Errorf("reading vite manifest: %w", err)
	}
	var m ViteManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parsing vite manifest: %w", err)
	}
	return m, nil
}

// NewManifestLookup creates a ManifestLookup backed by a Vite manifest.
func NewManifestLookup(m ViteManifest) staticurl.ManifestLookup {
	lookup := &viteManifestLookup{
		outputFiles: make(map[string]string, len(m)),
		styleFiles:  make(map[string][]string, len(m)),
	}
	for src, chunk := range m {
		lookup.outputFiles[src] = chunk.File
		lookup.styleFiles[src] = StyleFiles(m, src)
	}
	return lookup
}

// StyleFiles returns the output path of every stylesheet the given entry's
// chunk graph pulls in, imported chunks first so a shared stylesheet loads
// before the entry's own.
//
// A component that imports its own CSS (`import './ChartLegend.css'`) has that
// CSS extracted into whichever chunk Rollup places the component in, which is
// often a shared chunk with a name no template knows. The dev server injects
// those stylesheets through the module graph, so a page can look right in dev
// and render unstyled in a build unless the entry links them.
//
// Dynamic imports are left out; the browser loads their CSS with the chunk.
func StyleFiles(m ViteManifest, entry string) []string {
	var files []string
	seen := make(map[string]bool)
	walked := make(map[string]bool)

	var walk func(key string)
	walk = func(key string) {
		if walked[key] {
			return
		}
		walked[key] = true
		chunk, ok := m[key]
		if !ok {
			return
		}
		for _, imported := range chunk.Imports {
			walk(imported)
		}
		for _, css := range chunk.CSS {
			if seen[css] {
				continue
			}
			seen[css] = true
			files = append(files, css)
		}
	}
	walk(entry)

	return files
}

// GetOutputFile returns the hashed output path for a given source entry name,
// or empty string if not found in the manifest.
func (v *viteManifestLookup) GetOutputFile(filename string) string {
	if out, exists := v.outputFiles[filename]; exists {
		return out
	}
	return ""
}

func (v *viteManifestLookup) GetStyleFiles(entry string) []string {
	return v.styleFiles[entry]
}
