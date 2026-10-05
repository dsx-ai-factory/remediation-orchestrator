// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package staticurl

import (
	"context"
	"fmt"
	"path"
	"strings"
)

// Provider generates URLs for static file cache busting.
type Provider interface {
	// GetHashedURL returns the cache-busted URL path for the given filename.
	// For Vite-managed files, this returns the manifest output path (e.g. "assets/bundle-abc123.js").
	// For non-Vite files, this appends a content hash to the filename.
	GetHashedURL(filename string) string

	// GetStyleURLs returns the output paths of every stylesheet the build
	// emitted for an entry's chunk graph, in load order. These have no source
	// name a template could pass to GetHashedURL, so the entry links them
	// alongside its own script.
	GetStyleURLs(entry string) []string
}

// FileHashLookup looks up file hashes for cache busting.
type FileHashLookup interface {
	GetFileHash(filename string) string
}

// ManifestLookup resolves source entry names to Vite manifest output paths.
type ManifestLookup interface {
	GetOutputFile(filename string) string

	// GetStyleFiles returns the output paths of the stylesheets an entry's
	// chunk graph pulls in.
	GetStyleFiles(entry string) []string
}

// provider implements Provider
type provider struct {
	lookup   FileHashLookup
	manifest ManifestLookup
}

// contextKey is used for storing Provider in context
type contextKey struct{}

// NewProvider creates a new Provider with the given file hash lookup
func NewProvider(lookup FileHashLookup) Provider {
	return &provider{lookup: lookup}
}

// NewManifestProvider creates a Provider that resolves Vite manifest entries.
func NewManifestProvider(manifest ManifestLookup, fallback FileHashLookup) Provider {
	return &provider{lookup: fallback, manifest: manifest}
}

// NewContext returns a new context with the Provider injected
func NewContext(parent context.Context, p Provider) context.Context {
	return context.WithValue(parent, contextKey{}, p)
}

func FromContext(ctx context.Context) Provider {
	val := ctx.Value(contextKey{})
	if val == nil {
		return &provider{lookup: &noopLookup{}}
	}
	return val.(Provider)
}

func (p *provider) GetHashedURL(filename string) string {
	// Try Vite manifest first
	if p.manifest != nil {
		if out := p.manifest.GetOutputFile(filename); out != "" {
			return out
		}
	}

	// Fall back to content-hash-based cache busting
	hash := p.lookup.GetFileHash(filename)
	if hash == "" {
		return filename
	}

	hash = strings.Trim(hash, `"`)
	ext := path.Ext(filename)
	base := strings.TrimSuffix(filename, ext)

	if len(hash) > 8 {
		hash = hash[:8]
	}

	return fmt.Sprintf("%s.%s%s", base, hash, ext)
}

// GetStyleURLs implements Provider. Only a manifest-backed provider knows about
// chunk stylesheets; the hash-backed fallback serves files templates name
// themselves, and those already come through GetHashedURL.
func (p *provider) GetStyleURLs(entry string) []string {
	if p.manifest == nil {
		return nil
	}
	return p.manifest.GetStyleFiles(entry)
}

type noopLookup struct{}

func (n *noopLookup) GetFileHash(filename string) string {
	return ""
}

// NoopProvider returns a Provider that passes filenames through unchanged.
func NoopProvider() Provider {
	return NewProvider(&noopLookup{})
}
