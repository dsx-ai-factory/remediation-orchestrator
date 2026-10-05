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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DiskStore implements Store by scanning a directory tree.
// It expects binaries in format: {name}_{platform} (e.g., hello_bin_linux_x86_64 or hello_linux_x86_64)
// Platform must match one of the platforms defined in the build config.
type DiskStore struct {
	baseDir string

	// index maps baseName -> platform -> absolute path
	index map[string]map[string]string

	// cas maps checksum -> absolute path
	cas map[string]string

	// checksumIndex maps baseName -> platform -> checksum
	checksumIndex map[string]map[string]string
}

// NewDiskStore creates a DiskStore by scanning the given base directory.
func NewDiskStore(baseDir string) (*DiskStore, error) {
	store := &DiskStore{
		baseDir:       baseDir,
		index:         make(map[string]map[string]string),
		cas:           make(map[string]string),
		checksumIndex: make(map[string]map[string]string),
	}

	if err := store.scan(); err != nil {
		return nil, fmt.Errorf("failed to scan directory: %w", err)
	}

	return store, nil
}

// scan walks the directory tree and builds the index.
func (s *DiskStore) scan() error {
	return filepath.WalkDir(s.baseDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Skip directories we can't read
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			return nil
		}

		filename := filepath.Base(path)
		baseName, platform := parseNameAndPlatform(filename)

		// Skip files that don't match a known platform
		if platform == "" {
			return nil
		}

		baseName = strings.TrimSuffix(baseName, binarySuffix)

		if s.index[baseName] == nil {
			s.index[baseName] = make(map[string]string)
			s.checksumIndex[baseName] = make(map[string]string)
		}

		s.index[baseName][platform] = path

		checksum, err := computeChecksum(path)
		if err != nil {
			// Skip files we can't read, but don't fail entirely
			return nil
		}

		s.checksumIndex[baseName][platform] = checksum
		s.cas[checksum] = path

		return nil
	})
}

// Get returns a reader for the binary content identified by checksum.
func (s *DiskStore) Get(checksum string) (io.ReadCloser, error) {
	path, ok := s.cas[checksum]
	if !ok {
		return nil, fmt.Errorf("binary with checksum %q not found", checksum)
	}

	return os.Open(path)
}

// GetPath returns the absolute filesystem path to the binary identified by checksum.
func (s *DiskStore) GetPath(checksum string) (string, error) {
	path, ok := s.cas[checksum]
	if !ok {
		return "", fmt.Errorf("binary with checksum %q not found", checksum)
	}

	return path, nil
}

// Has checks if a binary with the given checksum exists in the store.
func (s *DiskStore) Has(checksum string) (bool, error) {
	_, ok := s.cas[checksum]
	return ok, nil
}

// Resolve returns the checksum for a given binary name and platform.
func (s *DiskStore) Resolve(baseName, platform string) (string, error) {
	platforms, ok := s.checksumIndex[baseName]
	if !ok {
		return "", fmt.Errorf("binary %q not registered", baseName)
	}

	checksum, ok := platforms[platform]
	if !ok {
		return "", fmt.Errorf("binary %q not available for platform %q", baseName, platform)
	}

	return checksum, nil
}

// GetBinary is a convenience method that combines Resolve + GetPath.
func (s *DiskStore) GetBinary(baseName, platform string) (string, string, error) {
	checksum, err := s.Resolve(baseName, platform)
	if err != nil {
		return "", "", err
	}

	path, err := s.GetPath(checksum)
	if err != nil {
		return "", "", err
	}

	return path, checksum, nil
}

// ListBinaries returns all available binary base names in the store.
func (s *DiskStore) ListBinaries() []string {
	names := make([]string, 0, len(s.index))
	for name := range s.index {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ListPlatforms returns all available platforms for a given binary.
func (s *DiskStore) ListPlatforms(baseName string) ([]string, error) {
	platforms, ok := s.index[baseName]
	if !ok {
		return nil, fmt.Errorf("binary %q not registered", baseName)
	}

	result := make([]string, 0, len(platforms))
	for platform := range platforms {
		result = append(result, platform)
	}
	sort.Strings(result)
	return result, nil
}

// computeChecksum computes the SHA256 checksum of a file.
func computeChecksum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}
