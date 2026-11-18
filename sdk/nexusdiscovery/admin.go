// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexusdiscovery

// WorkflowID identifies the deployment-wide discovery workflow and its type.
const WorkflowID = "nexus/discovery"

// FlushRequest identifies a full-cache invalidation. Reusing RequestID retries
// the same command without restarting discovery deadlines.
type FlushRequest struct {
	RequestID string `json:"request_id"`
}

// FlushStatus confirms that the shared discovery workflow applied an invalidation.
// It does not mean satellite rediscovery has completed.
type FlushStatus struct {
	RequestID  string `json:"request_id"`
	Generation int64  `json:"generation"`
}
