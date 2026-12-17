// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package objectstore

import (
	"context"
	"strings"

	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// UploadFileInActivity streams a file to an exact key in this module's bucket.
// Call it only inside an activity; it does not schedule a nested activity or
// fetch the uploaded object. Authentication remains owned by the module.
func (m *Module) UploadFileInActivity(ctx context.Context, file *scriptrt.File, objectKey string) error {
	// A storage URI can name its own bucket. This method takes a key in the configured bucket.
	scheme, _, hasSchemeSeparator := strings.Cut(objectKey, "://")
	isStorageURI := hasSchemeSeparator && !strings.ContainsRune(scheme, '/')
	if file == nil || objectKey == "" || isStorageURI {
		return temporal.NewNonRetryableApplicationError("a file and an object key within the configured bucket are required", "InvalidInput", nil)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reader, err := file.Open(ctx)
	if err != nil {
		return wrapFileUploadError(err, "reading file")
	}
	defer reader.Close()
	if err := m.activity.objectStoreProvider.Upload(ctx, m.activity.bucketName, objectKey, reader); err != nil {
		return wrapFileUploadError(err, "uploading file")
	}
	return nil
}
