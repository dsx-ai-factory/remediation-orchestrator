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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/gzhttp"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
)

// StaticDir is the filesystem path where frontend production assets are stored
// (e.g. "/var/static" in the OCI container). When non-empty and the directory exists,
// frontend assets are served from the filesystem.
// Set by cmd/maestro/app based on config.
var StaticDir string

// fileEntry represents a static file and its metadata
type fileEntry struct {
	path        string
	etag        string
	contentType string
	size        int64
	modTime     time.Time
	sourceFS    fs.FS // filesystem to open this file from (embed.FS or os.DirFS)
	// Compressed variants (if they exist)
	gzipPath string
	gzipEtag string
	gzipSize int64
	brPath   string
	brEtag   string
	brSize   int64
	zstdPath string
	zstdEtag string
	zstdSize int64
}

// staticFileIndex holds the pre-computed index of all static files
type staticFileIndex struct {
	mu             sync.RWMutex
	files          map[string]*fileEntry
	byEmbeddedPath map[string]*fileEntry
}

var (
	fileIndex     *staticFileIndex
	indexOnce     sync.Once
	indexBuildErr error
	manifest      ViteManifest
)

// fileHashLookup implements staticurl.FileHashLookup interface.
// Used as a fallback for files not in the Vite manifest.
type fileHashLookup struct{}

// GetFileHash implements staticurl.FileHashLookup interface
func (f *fileHashLookup) GetFileHash(filename string) string {
	entry := lookupFile(filename)
	if entry == nil {
		return ""
	}
	return entry.etag
}

// GetHashLookup returns the fallback FileHashLookup for non-Vite files.
func GetHashLookup() staticurl.FileHashLookup {
	return &fileHashLookup{}
}

// GetManifestProvider returns a Provider that resolves Vite manifest entries.
func GetManifestProvider() staticurl.Provider {
	if err := initializeIndex(); err != nil {
		return staticurl.NewProvider(&fileHashLookup{})
	}
	if manifest == nil {
		return staticurl.NewProvider(&fileHashLookup{})
	}
	return staticurl.NewManifestProvider(NewManifestLookup(manifest), &fileHashLookup{})
}

// mimeTypeByExtension returns the MIME type for the given file extension.
// Go's mime.TypeByExtension maps ".ts" to "video/mp2t" (MPEG-2 Transport Stream),
// which conflicts with TypeScript files and causes browsers to reject module scripts.
func mimeTypeByExtension(ext string) string {
	switch ext {
	case ".ts", ".tsx":
		return "text/javascript; charset=utf-8"
	default:
		ct := mime.TypeByExtension(ext)
		if ct == "" {
			return "application/octet-stream"
		}
		return ct
	}
}

// initializeIndex builds the static file index once at startup.
// All frontend assets come from the Vite build output under StaticDir.
func initializeIndex() error {
	indexOnce.Do(func() {
		fileIndex = &staticFileIndex{
			files:          make(map[string]*fileEntry),
			byEmbeddedPath: make(map[string]*fileEntry),
		}

		if StaticDir != "" {
			if fi, err := os.Stat(StaticDir); err == nil && fi.IsDir() {
				viteFS := os.DirFS(StaticDir)
				if m, err := ParseManifest(viteFS, "dist/.vite/manifest.json"); err != nil {
					slog.Warn("failed to parse vite manifest", "err", err)
				} else {
					manifest = m
				}
				if err := walkAndIndex(viteFS); err != nil {
					indexBuildErr = err
				}
			}
		}
	})
	return indexBuildErr
}

// walkAndIndex walks an fs.FS and adds all static files to the index.
func walkAndIndex(fsys fs.FS) error {
	return fs.WalkDir(fsys, ".", func(filePath string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}

		// Skip templates and compressed variants during initial scan
		if strings.HasPrefix(filePath, "templates/") ||
			strings.HasSuffix(filePath, ".gz") ||
			strings.HasSuffix(filePath, ".br") ||
			strings.HasSuffix(filePath, ".zst") {
			return nil
		}

		// Skip the manifest file itself
		if strings.HasSuffix(filePath, "manifest.json") && strings.Contains(filePath, ".vite") {
			return nil
		}

		// Get file info
		info, err := d.Info()
		if err != nil {
			return nil
		}

		// Calculate ETag from content
		data, err := fs.ReadFile(fsys, filePath)
		if err != nil {
			return nil
		}
		etag := calculateETag(data)

		// Determine content type
		ext := filepath.Ext(filePath)
		contentType := mimeTypeByExtension(ext)

		entry := &fileEntry{
			path:        filePath,
			etag:        etag,
			contentType: contentType,
			size:        info.Size(),
			modTime:     info.ModTime(),
			sourceFS:    fsys,
		}

		// Check for compressed variants
		if gzData, err := fs.ReadFile(fsys, filePath+".gz"); err == nil {
			entry.gzipPath = filePath + ".gz"
			entry.gzipEtag = calculateETag(gzData)
			if gzInfo, err := fs.Stat(fsys, entry.gzipPath); err == nil {
				entry.gzipSize = gzInfo.Size()
			}
		}

		if brData, err := fs.ReadFile(fsys, filePath+".br"); err == nil {
			entry.brPath = filePath + ".br"
			entry.brEtag = calculateETag(brData)
			if brInfo, err := fs.Stat(fsys, entry.brPath); err == nil {
				entry.brSize = brInfo.Size()
			}
		}

		if zstData, err := fs.ReadFile(fsys, filePath+".zst"); err == nil {
			entry.zstdPath = filePath + ".zst"
			entry.zstdEtag = calculateETag(zstData)
			if zstInfo, err := fs.Stat(fsys, entry.zstdPath); err == nil {
				entry.zstdSize = zstInfo.Size()
			}
		}

		// Store in index with multiple possible paths
		fileIndex.byEmbeddedPath[filePath] = entry

		// Add mappings for different ways to request this file
		basename := filepath.Base(filePath)
		fileIndex.files[basename] = entry
		fileIndex.files[filePath] = entry

		// Also check for path suffix matches
		parts := strings.Split(filePath, "/")
		for i := 1; i < len(parts); i++ {
			suffix := strings.Join(parts[i:], "/")
			if _, exists := fileIndex.files[suffix]; !exists {
				fileIndex.files[suffix] = entry
			}
		}

		return nil
	})
}

// calculateETag generates an ETag from file content
func calculateETag(data []byte) string {
	hash := sha256.Sum256(data)
	return `"` + hex.EncodeToString(hash[:16]) + `"` // Use first 16 bytes of hash for shorter ETags
}

// lookupFile finds a file entry by request path.
// Vite output files have hashes in their filenames (e.g. "assets/bundle-abc123.js")
// and are indexed by their full path under StaticDir.
func lookupFile(requestPath string) *fileEntry {
	if err := initializeIndex(); err != nil {
		return nil
	}

	fileIndex.mu.RLock()
	defer fileIndex.mu.RUnlock()

	if entry, ok := fileIndex.files[requestPath]; ok {
		return entry
	}

	// Try with dist/ prefix for Vite output files
	if entry, ok := fileIndex.files["dist/"+requestPath]; ok {
		return entry
	}

	return nil
}

// compressionType represents a supported compression algorithm
type compressionType struct {
	name      string
	extension string
	priority  int // higher is better
}

var compressionTypes = []compressionType{
	{name: "zstd", extension: ".zst", priority: 4},
	{name: "br", extension: ".br", priority: 3},
	{name: "gzip", extension: ".gz", priority: 2},
}

// parseAcceptEncoding parses the Accept-Encoding header and returns supported encodings
func parseAcceptEncoding(header string) map[string]float64 {
	encodings := make(map[string]float64)
	if header == "" {
		return encodings
	}

	parts := strings.Split(header, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		// Parse quality value if present (e.g., "gzip;q=0.8")
		encoding := part
		quality := 1.0
		if idx := strings.Index(part, ";"); idx != -1 {
			encoding = strings.TrimSpace(part[:idx])
			qPart := strings.TrimSpace(part[idx+1:])
			if strings.HasPrefix(qPart, "q=") {
				if q, err := parseQuality(qPart[2:]); err == nil {
					quality = q
				}
			}
		}

		// Map deflate to gzip as they're compatible
		if encoding == "deflate" {
			encoding = "gzip"
		}

		encodings[encoding] = quality
	}

	return encodings
}

func parseQuality(s string) (float64, error) {
	var q float64
	_, err := fmt.Sscanf(s, "%f", &q)
	return q, err
}

// selectBestCompression chooses the best compression based on Accept-Encoding
func selectBestCompression(acceptEncoding string) *compressionType {
	encodings := parseAcceptEncoding(acceptEncoding)

	var best *compressionType
	bestScore := 0.0

	for i := range compressionTypes {
		ct := &compressionTypes[i]
		if quality, ok := encodings[ct.name]; ok && quality > 0 {
			score := quality * float64(ct.priority)
			if score > bestScore {
				bestScore = score
				best = ct
			}
		}
	}

	return best
}

func Serve(w http.ResponseWriter, r *http.Request) {
	// Prevent upstream gzip middleware from compressing again
	w.Header().Set(gzhttp.HeaderNoCompression, "y")

	requestedFile := r.PathValue("file")
	if requestedFile == "" {
		ListStaticFiles(w, r)
		return
	}
	// Clean the path to prevent directory traversal
	requestedFile = path.Clean(requestedFile)

	// Look up file in the pre-built index
	entry := lookupFile(requestedFile)
	if entry == nil {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, "File not found: %s", requestedFile)
		return
	}

	// Determine the best compression based on Accept-Encoding
	acceptEncoding := r.Header.Get("Accept-Encoding")
	compression := selectBestCompression(acceptEncoding)

	// Select the appropriate file variant and ETag
	var filePath string
	var etag string
	var needsEncoding bool

	if compression != nil {
		switch compression.name {
		case "zstd":
			if entry.zstdPath != "" {
				filePath = entry.zstdPath
				etag = entry.zstdEtag
				needsEncoding = true
			}
		case "br":
			if entry.brPath != "" {
				filePath = entry.brPath
				etag = entry.brEtag
				needsEncoding = true
			}
		case "gzip":
			if entry.gzipPath != "" {
				filePath = entry.gzipPath
				etag = entry.gzipEtag
				needsEncoding = true
			}
		}
	}

	// Fall back to uncompressed if no compressed version or not requested
	if filePath == "" {
		filePath = entry.path
		etag = entry.etag
		needsEncoding = false
	}

	// Check If-None-Match header for ETag validation
	if clientEtag := r.Header.Get("If-None-Match"); clientEtag != "" {
		if clientEtag == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	// Set response headers
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", entry.contentType)
	w.Header().Add("Vary", "Accept-Encoding")

	if needsEncoding && compression != nil {
		w.Header().Set("Content-Encoding", compression.name)
	}

	// Set cache control headers based on file type
	setCacheHeaders(w, entry)

	// Open and serve the file from the entry's source filesystem
	file, err := entry.sourceFS.Open(filePath)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	defer file.Close()

	// Use http.ServeContent for proper range request handling
	// We need to wrap our fs.File to provide Seek capability
	if seeker, ok := file.(io.ReadSeeker); ok {
		http.ServeContent(w, r, entry.path, entry.modTime, seeker)
	} else {
		_, _ = io.Copy(w, file)
	}
}

// setCacheHeaders sets appropriate cache control headers based on file type
func setCacheHeaders(w http.ResponseWriter, entry *fileEntry) {
	// Vite output files live in assets/ and have content hashes in their filenames - immutable
	if strings.Contains(entry.path, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else if strings.HasSuffix(entry.path, ".html") {
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	} else if strings.HasSuffix(entry.path, ".js.map") {
		w.Header().Set("Cache-Control", "public, max-age=31536000")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600, stale-while-revalidate=86400")
	}
}

// ListStaticFiles serves the bundle visualizer HTML generated by rollup-plugin-visualizer.
// The stats.html file is produced at build time and included in the dist/ tree.
func ListStaticFiles(w http.ResponseWriter, r *http.Request) {
	entry := lookupFile("stats.html")
	if entry == nil {
		http.Error(w, "Bundle visualizer not available (only generated in production builds)", http.StatusNotFound)
		return
	}

	file, err := entry.sourceFS.Open(entry.path)
	if err != nil {
		http.Error(w, "Failed to read bundle visualizer", http.StatusInternalServerError)
		return
	}
	defer file.Close()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	io.Copy(w, file)
}
