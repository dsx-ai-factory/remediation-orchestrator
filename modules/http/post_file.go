// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package http

import (
	"context"
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// PostFile performs one streamed POST using the HTTP module's auth profiles,
// token cache, and file sources. It performs direct I/O and must not be called
// from workflow code; the calling activity owns its retry policy. HTTP statuses
// remain responses. Header secrets must already be authorized in ctx, and ctx
// must retain the worker's file source registry.
//
// For example, inside an activity:
//
//	response, err := httpModule.PostFile(ctx, endpoint, file, nil, "intake", "application/json")
func (m *Module) PostFile(ctx context.Context, url string, file *scriptrt.File, headers map[string]string, auth, contentType string) (*Response, error) {
	if file == nil {
		return nil, fmt.Errorf("http: POST file is required")
	}
	return m.sa.Post(ctx, requestActivityArgs{
		URL:         url,
		BodyFile:    file,
		Headers:     headers,
		AuthProfile: auth,
		ContentType: contentType,
	})
}
