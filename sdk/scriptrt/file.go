// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"sync"
)

type fileSourceRegistryContextKey struct{}

// FileSourceSpec is module-declared file-source data consumed by module loading.
type FileSourceSpec struct {
	Name   string
	Source FileSource
}

// FileSourceRegistry groups file sources for a static load or a single tenant.
type FileSourceRegistry struct {
	mu          sync.RWMutex
	fileSources map[string]FileSource
}

// NewFileSourceRegistry creates an empty registry for one load boundary.
func NewFileSourceRegistry() *FileSourceRegistry {
	return &FileSourceRegistry{
		fileSources: make(map[string]FileSource),
	}
}

// Register makes a file source available by name in this registry.
func (r *FileSourceRegistry) Register(name string, fs FileSource) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fileSources[name] = fs
}

// Get returns the file source registered for name.
func (r *FileSourceRegistry) Get(name string) FileSource {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.fileSources[name]
}

// WithFileSourceRegistry marks an activity context as tenant-scoped for File.Open.
func WithFileSourceRegistry(ctx context.Context, registry *FileSourceRegistry) context.Context {
	return context.WithValue(ctx, fileSourceRegistryContextKey{}, registry)
}

// We need to keep track of registered FileSources for the UnmarshalJSON function,
// so we add this variable to the package-level scope.
var fileSources = NewFileSourceRegistry()

// RegisterFileSource sets up a FileSource for use in json decoding
// globals are terrible, but required for injecting code into the json
// decoding process.
func RegisterFileSource(name string, fs FileSource) {
	fileSources.Register(name, fs)
}

func getFileSource(name string) FileSource {
	return fileSources.Get(name)
}

type fileSourceFromFS struct {
	fs fs.FS
}

func (fs *fileSourceFromFS) OpenFile(ctx context.Context, name string, internalID string) (io.ReadCloser, error) {
	file, err := fs.fs.Open(internalID)
	if err != nil {
		return nil, err
	}

	return file, nil
}

// FileSourceFromFS is a convienient wrapper to use when you have a fs.FS and want to RegisterFileSource
func FileSourceFromFS(fs fs.FS) FileSource {
	return &fileSourceFromFS{fs: fs}
}

// FileSource must always be used as a part of an activity
// that also reads the data passed in
// temporal does -not- allow large blobs to be passed as activity inputs/outputs
type FileSource interface {
	OpenFile(ctx context.Context, name string, internalID string) (io.ReadCloser, error)
}

// File is a small struct for modules that are loaded by scriptrt to use
// to pass file/blob like data around without putting blobs in Temporal payloads.
// File implements starlark.Value to skip use of convert
type File struct {
	Name string `json:"name"`

	FileSource           string `json:"file_source"`
	FileSourceInternalID string `json:"file_source_internal_id"`
	Size                 int64  `json:"size,omitempty"` // Size of the file in bytes, if known
}

// Open creates a new reader for this file.
// A scoped registry on ctx is tenant-local; without one, Open uses the legacy global registry.
func (f *File) Open(ctx context.Context) (io.ReadCloser, error) {
	var fileSource FileSource
	if registry, ok := ctx.Value(fileSourceRegistryContextKey{}).(*FileSourceRegistry); ok {
		fileSource = registry.Get(f.FileSource)
	} else {
		fileSource = getFileSource(f.FileSource)
	}
	if fileSource == nil {
		return nil, fmt.Errorf("file source %q is not registered", f.FileSource)
	}

	return fileSource.OpenFile(ctx, f.Name, f.FileSourceInternalID)
}

func (f *File) Attrs() StarDict {
	return StarDict{
		"name":        MakeStarValue("The name of the file", f.Name),
		"file_source": MakeStarValue("The file source.", f.FileSource),
		"size":        MakeStarValue("The size of the file in bytes.", f.Size),
	}
}

// NewFile creates a new File with the given name, source, and internal ID
func NewFile(name, source, internalID string) *File {
	return &File{
		Name:                 name,
		FileSource:           source,
		FileSourceInternalID: internalID,
	}
}

// NewFileWithSize creates a new File with the given name, source, internal ID, and size
func NewFileWithSize(name, source, internalID string, size int64) *File {
	return &File{
		Name:                 name,
		FileSource:           source,
		FileSourceInternalID: internalID,
		Size:                 size,
	}
}

// DetermineSize attempts to determine the size of a file by reading it completely
// This is a helper function for file sources that don't know the size in advance
func DetermineSize(ctx context.Context, file *File) (int64, error) {
	if file.Size > 0 {
		return file.Size, nil
	}

	rc, err := file.Open(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to open file: %w", err)
	}
	defer rc.Close()

	// Copy to io.Discard to count bytes without buffering the content
	size, err := io.Copy(io.Discard, rc)
	if err != nil {
		return 0, fmt.Errorf("failed to read file: %w", err)
	}

	// Update the file's size
	file.Size = size
	return size, nil
}
