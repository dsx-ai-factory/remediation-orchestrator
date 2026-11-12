// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"context"
	"net/http"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

type rawPublicationAdapter struct{}

func (rawPublicationAdapter) Prepare(ctx context.Context, document *scriptrt.File, _ publicationMetadata) (context.Context, *scriptrt.File) {
	return ctx, document
}

func (rawPublicationAdapter) Accepted(response *httpmodule.Response) bool {
	return response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices
}
