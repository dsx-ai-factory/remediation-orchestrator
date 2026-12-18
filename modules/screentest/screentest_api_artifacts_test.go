// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse/httpresponsetest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

// serveRunArtifacts goes through the module's own route table, so the patterns
// and the path value extraction are the production ones.
func serveRunArtifacts(m *Module, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	runArtifactsMux(m).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func runArtifactsMux(m *Module) *http.ServeMux {
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	return mux
}

// TestAPIRunArtifacts shares one database across the listing subtests: the
// handler needs it only for the orchestration existence check, and each
// embedded instance costs about a second of the package's tight time budget.
func TestAPIRunArtifacts(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	insertTestScreentestRun(t, pool, t.Context(), "artifacts-mapping")

	// Pins the response mapping, in particular that the object-store location
	// stays internal and surfaces only as the downloadable flag.
	t.Run("maps rows and paginates", func(t *testing.T) {
		resultID := int64(42)
		testName := "nccl_allreduce"
		createdAt := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
		var gotWorkflowID string
		var gotPage, gotPageSize int
		m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
			getArtifactsForWorkflowFn: func(_ context.Context, workflowID string, page, pageSize int) (*results.GetArtifactsForWorkflowPage, error) {
				gotWorkflowID, gotPage, gotPageSize = workflowID, page, pageSize
				return &results.GetArtifactsForWorkflowPage{
					Rows: []*results.RunArtifactRow{
						{
							ArtifactID:         7,
							ProducerArtifactID: "a-1",
							SummaryID:          3,
							ResultID:           &resultID,
							ChildRunID:         "child-run-1",
							TestName:           &testName,
							Name:               "nccl.log",
							Location:           "s3://bucket/run1/nccl.log",
							Type:               "log",
							CreatedAt:          createdAt,
						},
						{
							ArtifactID:         8,
							ProducerArtifactID: "a-2",
							SummaryID:          3,
							ChildRunID:         "child-run-1",
							Name:               `..\..\pending\env.json`,
							Location:           "/shared/example/run1/env.json",
							Type:               "json",
							CreatedAt:          createdAt,
						},
					},
					TotalCount: 5,
				}, nil
			},
		}}

		rec := serveRunArtifacts(m, "/api/v1/screen-test/runs/wf-artifacts-mapping/artifacts?page=2&page_size=2")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
		}
		if gotWorkflowID != "wf-artifacts-mapping" || gotPage != 2 || gotPageSize != 2 {
			t.Errorf("store called with (%q, %d, %d), want (wf-artifacts-mapping, 2, 2)", gotWorkflowID, gotPage, gotPageSize)
		}

		var resp runArtifactsResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
		}
		if resp.TotalCount != 5 || resp.Page != 2 || resp.PageSize != 2 || !resp.HasMore {
			t.Errorf("envelope = total %d page %d size %d has_more %v, want 5/2/2/true", resp.TotalCount, resp.Page, resp.PageSize, resp.HasMore)
		}
		if len(resp.Data) != 2 {
			t.Fatalf("len(Data) = %d, want 2", len(resp.Data))
		}

		linked := resp.Data[0]
		if linked.ArtifactID != 7 || linked.ProducerArtifactID != "a-1" || linked.SummaryID != 3 ||
			linked.ChildRunID != "child-run-1" || linked.Name != "nccl.log" || linked.Type != "log" ||
			!linked.Downloadable || !linked.CreatedAt.Equal(createdAt) {
			t.Errorf("linked artifact = %+v", linked)
		}
		if linked.ResultID == nil || *linked.ResultID != resultID || linked.TestName == nil || *linked.TestName != testName {
			t.Errorf("linked artifact owner = result_id %v test_name %v, want %d %q", linked.ResultID, linked.TestName, resultID, testName)
		}

		runLevel := resp.Data[1]
		if runLevel.ResultID != nil || runLevel.TestName != nil || runLevel.Downloadable {
			t.Errorf("run-level artifact = %+v, want no owner and not downloadable", runLevel)
		}
		// Producers control name, so a traversal-shaped one must come back as a
		// bare file name a caller can use verbatim.
		if runLevel.Name != "env.json" {
			t.Errorf("run-level artifact name = %q, want env.json", runLevel.Name)
		}

		body := rec.Body.String()
		if strings.Contains(body, "s3://") || strings.Contains(body, "/lustre/") {
			t.Errorf("response leaks object-store locations: %s", body)
		}
		// A caller must be able to tell "no owner" apart from a missing key.
		if !strings.Contains(body, `"result_id":null`) || !strings.Contains(body, `"test_name":null`) {
			t.Errorf("nullable owner fields must serialize as null: %s", body)
		}
	})

	t.Run("no results store returns 503", func(t *testing.T) {
		m := &Module{logger: slogt.New(t), pool: pool}
		if rec := serveRunArtifacts(m, "/api/v1/screen-test/runs/wf-artifacts-mapping/artifacts"); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("status = %d, want 503 (body %q)", rec.Code, rec.Body.String())
		}
	})

	t.Run("unknown orchestration returns 404 without querying the store", func(t *testing.T) {
		called := false
		m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
			getArtifactsForWorkflowFn: func(context.Context, string, int, int) (*results.GetArtifactsForWorkflowPage, error) {
				called = true
				return &results.GetArtifactsForWorkflowPage{}, nil
			},
		}}
		rec := serveRunArtifacts(m, "/api/v1/screen-test/runs/wf-does-not-exist/artifacts")
		if rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404 (body %q)", rec.Code, rec.Body.String())
		}
		if called {
			t.Error("store was queried for an orchestration that does not exist")
		}
	})

	t.Run("store failure returns 500", func(t *testing.T) {
		m := &Module{logger: slogt.New(t), pool: pool, resultsStore: &stubResultsStore{
			getArtifactsForWorkflowFn: func(context.Context, string, int, int) (*results.GetArtifactsForWorkflowPage, error) {
				return nil, errors.New("connection reset")
			},
		}}
		rec := serveRunArtifacts(m, "/api/v1/screen-test/runs/wf-artifacts-mapping/artifacts")
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500 (body %q)", rec.Code, rec.Body.String())
		}
	})
}

func TestAPIRunArtifactDownloadURL(t *testing.T) {
	logger := slogt.New(t)
	const target = "/api/v1/screen-test/run-artifacts/7/download-url"

	artifactAt := func(location string) *results.ScreentestRunArtifact {
		return &results.ScreentestRunArtifact{ID: 7, ParsedArtifact: parser.ParsedArtifact{Name: "nccl.log", Location: location}}
	}
	storeReturning := func(a *results.ScreentestRunArtifact, err error) *stubResultsStore {
		return &stubResultsStore{getArtifactFn: func(int64) (*results.ScreentestRunArtifact, error) { return a, err }}
	}
	// A provider that fails loudly, for paths that must answer before signing.
	mustNotSign := &stubPresignedURLProvider{err: errors.New("presign must not be reached")}

	t.Run("no object storage returns 503", func(t *testing.T) {
		m := &Module{logger: logger, resultsStore: &stubResultsStore{}}
		if rec := serveRunArtifacts(m, target); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("status = %d, want 503", rec.Code)
		}
	})

	t.Run("invalid artifact ID returns 400 in both response forms", func(t *testing.T) {
		mux := runArtifactsMux(&Module{logger: logger, resultsStore: &stubResultsStore{}, presignedURLProvider: mustNotSign})
		for _, id := range []string{"abc", "0", "-7"} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/run-artifacts/"+id+"/download-url", nil)
			for _, asJSON := range []bool{false, true} {
				accept := ""
				if asJSON {
					accept = "application/json"
				}
				rec := httpresponsetest.Serve(t, mux, req, accept)
				httpresponsetest.AssertError(t, rec, http.StatusBadRequest, "invalid artifact ID", "", asJSON)
			}
		}
	})

	t.Run("unknown artifact returns 404", func(t *testing.T) {
		m := &Module{
			logger:               logger,
			resultsStore:         storeReturning(nil, fmt.Errorf("artifact_id 7: %w", results.ErrArtifactNotFound)),
			presignedURLProvider: mustNotSign,
		}
		if rec := serveRunArtifacts(m, target); rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("artifact not yet in object storage returns 404", func(t *testing.T) {
		m := &Module{
			logger:               logger,
			resultsStore:         storeReturning(artifactAt("/shared/example/run1/nccl.log"), nil),
			presignedURLProvider: mustNotSign,
		}
		if rec := serveRunArtifacts(m, target); rec.Code != http.StatusNotFound {
			t.Errorf("status = %d, want 404 (body %q)", rec.Code, rec.Body.String())
		}
	})

	t.Run("rejects query parameters, including the retired ttl", func(t *testing.T) {
		m := &Module{
			logger:               logger,
			resultsStore:         storeReturning(artifactAt("s3://bucket/run1/nccl.log"), nil),
			presignedURLProvider: mustNotSign,
		}
		if rec := serveRunArtifacts(m, target+"?ttl=15m"); rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
		}
	})

	t.Run("reduces a producer-controlled name to a bare file name", func(t *testing.T) {
		hostile := &results.ScreentestRunArtifact{ID: 7, ParsedArtifact: parser.ParsedArtifact{
			Name: "../../.ssh/authorized_keys", Location: "s3://bucket/run1/payload",
		}}
		m := &Module{
			logger:               logger,
			resultsStore:         storeReturning(hostile, nil),
			presignedURLProvider: &stubPresignedURLProvider{url: "https://s3.example.com/presigned"},
		}
		rec := serveRunArtifacts(m, target)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
		}
		var resp artifactDownloadURLResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decoding response: %v", err)
		}
		if resp.Name != "authorized_keys" {
			t.Errorf("name = %q, want authorized_keys", resp.Name)
		}

		// A name that reduces to nothing falls back to the row ID, as in the archive.
		hostile.Name = ".."
		rec = serveRunArtifacts(m, target)
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decoding fallback response: %v (body %q)", err, rec.Body.String())
		}
		if resp.Name != "artifact-7" {
			t.Errorf("fallback name = %q, want artifact-7", resp.Name)
		}
	})

	t.Run("presign failure returns 500", func(t *testing.T) {
		m := &Module{
			logger:               logger,
			resultsStore:         storeReturning(artifactAt("s3://bucket/run1/nccl.log"), nil),
			presignedURLProvider: &stubPresignedURLProvider{err: errors.New("signer unavailable")},
		}
		if rec := serveRunArtifacts(m, target); rec.Code != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("returns the link with the fixed one-hour expiry", func(t *testing.T) {
		provider := &stubPresignedURLProvider{urlForPath: func(p string) string {
			return "https://s3.example.com/presigned/" + path.Base(p)
		}}
		m := &Module{
			logger:               logger,
			resultsStore:         storeReturning(artifactAt("s3://bucket/run1/nccl.log"), nil),
			presignedURLProvider: provider,
		}

		before := time.Now()
		rec := serveRunArtifacts(m, target)
		after := time.Now()
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "private, no-store" {
			t.Errorf("Cache-Control = %q, want private, no-store on a bearer URL", cc)
		}

		var resp artifactDownloadURLResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
		}
		if resp.ArtifactID != 7 || resp.Name != "nccl.log" || resp.Method != http.MethodGet ||
			resp.URL != "https://s3.example.com/presigned/nccl.log" {
			t.Errorf("response = %+v", resp)
		}
		if provider.gotDuration != presignedURLExpiry {
			t.Errorf("signer asked for %s, want %s", provider.gotDuration, presignedURLExpiry)
		}
		// expires_at derives from the expiry handed to the signer, so it must
		// fall in the window the request itself took.
		if resp.ExpiresAt.Before(before.Add(presignedURLExpiry)) || resp.ExpiresAt.After(after.Add(presignedURLExpiry)) {
			t.Errorf("expires_at = %s, want within [%s, %s]", resp.ExpiresAt, before.Add(presignedURLExpiry), after.Add(presignedURLExpiry))
		}
	})
}
