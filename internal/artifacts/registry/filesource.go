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
	"context"
	"fmt"
	"io"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// FileSourceName is shared by artifact file references and module-declared source specs.
const FileSourceName = "artifacts"

type fileSource struct{}

func newFileSource() scriptrt.FileSource {
	return &fileSource{}
}

// FileSourceSpec exposes artifacts to tenant-scoped registries through the module provider path.
func FileSourceSpec() scriptrt.FileSourceSpec {
	return scriptrt.FileSourceSpec{Name: FileSourceName, Source: newFileSource()}
}

// OpenFile opens a binary by checksum.
// name is the binary base name (for reference/logging)
// internalID is the SHA256 checksum
func (fs *fileSource) OpenFile(ctx context.Context, name string, internalID string) (io.ReadCloser, error) {
	if internalID == "" {
		return nil, fmt.Errorf("checksum cannot be empty")
	}

	reader, err := Default.Get(internalID)
	if err != nil {
		return nil, fmt.Errorf("failed to get binary %q with checksum %q: %w", name, internalID, err)
	}

	return reader, nil
}
