// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package objectstore

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

const (
	fileSourceInternalIDTemplate       = "s3://%s/%s"
	fileSourceInternalIDTemplatePrefix = "s3://"
)

type FileSource struct {
	objectStoreProvider ObjectStoreProvider
}

func newFileSource(objectStoreProvider ObjectStoreProvider) scriptrt.FileSource {
	return &FileSource{
		objectStoreProvider: objectStoreProvider,
	}
}

func (fs *FileSource) OpenFile(ctx context.Context, name string, internalID string) (io.ReadCloser, error) {
	if name == "" {
		return nil, fmt.Errorf("name cannot be empty")
	}

	if internalID == "" {
		return nil, fmt.Errorf("internal ID cannot be empty")
	}

	fd, err := parseInternalID(internalID)
	if err != nil {
		return nil, fmt.Errorf("parsing internalID: %w", err)
	}

	fileReadCloser, err := fs.objectStoreProvider.GetObjectReader(ctx, fd.bucketName, fd.filePath, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("creating opaque: %w", err)
	}

	return fileReadCloser, nil
}

type fileDetails struct {
	bucketName     string
	filePath       string
	fileSourceName string
}

func (fd *fileDetails) Name() string {
	return fd.filePath
}

func (fd *fileDetails) FileSourceName() string {
	return fd.fileSourceName
}

func (fd *fileDetails) InternalID() string {
	if fd.bucketName == "" || fd.filePath == "" {
		return ""
	}

	return fmt.Sprintf(fileSourceInternalIDTemplate, fd.bucketName, fd.filePath)
}

func parseInternalID(id string) (*fileDetails, error) {
	if id == "" {
		return nil, fmt.Errorf("id cannot be empty")
	}

	// validating id matches ObjectStoreFileSourceInternalIDTemplate
	if !strings.HasPrefix(id, fileSourceInternalIDTemplatePrefix) {
		return nil, fmt.Errorf("invalid id provided")
	}
	id = strings.TrimPrefix(id, fileSourceInternalIDTemplatePrefix)

	// validating different parts of the id
	parts := strings.Split(id, "/")

	if len(parts) <= 1 {
		return nil, fmt.Errorf("invalid id provided")
	}

	// validating bucket name
	bucketName := parts[0]
	if bucketName == "" {
		return nil, fmt.Errorf("invalid id provided")
	}

	// validatin file path
	filePath := strings.Join(parts[1:], "/")
	if filePath == "" {
		return nil, fmt.Errorf("invalid id provided")
	}

	return &fileDetails{
		bucketName: bucketName,
		filePath:   filePath,
	}, nil
}
