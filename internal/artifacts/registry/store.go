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

import "io"

// Store is a content-addressable storage interface for binaries.
// It provides two layers:
//  1. Content Layer (CAS): checksum -> binary data
//  2. Index Layer: (baseName, platform) -> checksum
type Store interface {
	// Get returns a reader for the binary content identified by checksum.
	// The caller is responsible for closing the reader.
	Get(checksum string) (io.ReadCloser, error)

	// GetPath returns the absolute filesystem path to the binary identified by checksum.
	// This is useful when the binary needs to be executed directly.
	GetPath(checksum string) (string, error)

	// Has checks if a binary with the given checksum exists in the store.
	Has(checksum string) (bool, error)

	// Resolve returns the checksum for a given binary name and platform.
	// This is the index layer that maps names to content addresses.
	Resolve(baseName, platform string) (checksum string, err error)

	// GetBinary is a convenience method that combines Resolve + GetPath.
	// It returns both the path and checksum for a named binary.
	GetBinary(baseName, platform string) (path string, checksum string, err error)

	// ListBinaries returns all available binary base names in the store.
	ListBinaries() []string

	// ListPlatforms returns all available platforms for a given binary.
	ListPlatforms(baseName string) ([]string, error)
}
