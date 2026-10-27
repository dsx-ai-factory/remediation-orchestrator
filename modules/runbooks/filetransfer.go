// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"
)

// Keep this ID stable because Temporal records it in workflow history.
const uploadDirectoryChangeID = "runbooks-presigned-directory-upload"

type directoryUploader interface {
	UploadDirectory(workflow.Context, filetransfer.UploadDirectoryArgs) error
}

func recordUploadDirectoryVersion(ctx workflow.Context) {
	// Keep the retired boundary so unexpected older histories fail here.
	workflow.GetVersion(ctx, uploadDirectoryChangeID, workflow.Version(1), workflow.Version(1))
}
