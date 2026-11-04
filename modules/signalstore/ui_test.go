// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package signalstore

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

type emptyListTemporalClient struct {
	client.Client
}

func (emptyListTemporalClient) ListWorkflow(context.Context, *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
	return &workflowservice.ListWorkflowExecutionsResponse{}, nil
}

func TestWorkflowSignalsPageEscapesMetadata(t *testing.T) {
	ctx := temporalutil.WithClient(context.Background(), emptyListTemporalClient{})
	sui := &ui{client: signalstore.New(dbtest.NewMaestroTestDB(t))}
	if _, err := sui.client.Create(ctx, "test-kind", "test-workflow", "test-run", map[string]any{"note": `"><img src=x>`}); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()

	sui.workflowSignalsPage(rr, httptest.NewRequest(http.MethodGet, "/system/signals/", nil).WithContext(ctx))

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rr.Code, http.StatusOK, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "Copy all metadata") {
		t.Fatal("response has no metadata sub-row")
	}
	if strings.Contains(rr.Body.String(), "<img src=x>") {
		t.Error("signal metadata injected markup into the page")
	}
	if !strings.Contains(rr.Body.String(), `value="note: &#34;&gt;&lt;img src=x&gt;"`) {
		t.Error("copy button does not carry the escaped metadata")
	}
}
