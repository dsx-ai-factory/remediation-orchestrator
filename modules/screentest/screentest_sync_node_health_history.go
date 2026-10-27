// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const (
	syncNodeHealthHistoryPageLimit = 1000
	nodeHealthHistoryPath          = "/api/v1/screen-test/node-health-history"
)

type authRoundTripper struct {
	rt           http.RoundTripper
	tenantID     string
	clientID     string
	clientSecret string
	apiScope     string
	mu           sync.Mutex
	token        string
	expiresAt    time.Time
}

func (art *authRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.TrimSpace(art.tenantID) == "" {
		return nil, fmt.Errorf("sync_node_health_history_entra_tenant_id is required for authenticated requests")
	}
	art.mu.Lock()
	if time.Now().After(art.expiresAt.Add(-1 * time.Minute)) {
		cred, err := azidentity.NewClientSecretCredential(art.tenantID, art.clientID, art.clientSecret, nil)
		if err != nil {
			art.mu.Unlock()
			return nil, fmt.Errorf("failed to create credential: %w", err)
		}
		token, err := cred.GetToken(r.Context(), policy.TokenRequestOptions{Scopes: []string{art.apiScope}})
		if err != nil {
			art.mu.Unlock()
			return nil, fmt.Errorf("failed to get auth token: %w", err)
		}
		art.token = token.Token
		art.expiresAt = token.ExpiresOn
	}
	token := art.token
	art.mu.Unlock()

	r.Header.Set("X-Nvproxy-Auth-Token", token)
	return art.rt.RoundTrip(r)
}

type nodeHealthStore interface {
	GetMaxNodeHealthHistoryID(ctx context.Context) (int64, error)
	UpsertNodeHealth(ctx context.Context, records []*results.NodeHealthHistory) error
}

type syncNodeHealthHistoryActivities struct {
	store          nodeHealthStore
	config         *ModuleConfig
	syncHTTPClient *http.Client
}

type (
	getMaxNodeHealthHistoryIDArgs   struct{}
	getMaxNodeHealthHistoryIDResult struct {
		MaxID int64
	}
)

func (a *syncNodeHealthHistoryActivities) getMaxNodeHealthHistoryID(ctx context.Context, _ getMaxNodeHealthHistoryIDArgs) (*getMaxNodeHealthHistoryIDResult, error) {
	maxID, err := a.store.GetMaxNodeHealthHistoryID(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get max node health history id: %w", err)
	}
	return &getMaxNodeHealthHistoryIDResult{MaxID: maxID}, nil
}

type (
	upsertNodeHealthArgs struct {
		Records []*results.NodeHealthHistory
	}
	upsertNodeHealthResult struct{}
)

func (a *syncNodeHealthHistoryActivities) upsertNodeHealth(ctx context.Context, args upsertNodeHealthArgs) (*upsertNodeHealthResult, error) {
	if err := a.store.UpsertNodeHealth(ctx, args.Records); err != nil {
		return nil, fmt.Errorf("failed to upsert node health: %w", err)
	}
	return &upsertNodeHealthResult{}, nil
}

type (
	fetchRemoteNodeHealthHistoryArgs struct {
		OffsetID int64
		Limit    int
	}
	fetchRemoteNodeHealthHistoryResult struct {
		Records      []*results.NodeHealthHistory
		NextOffsetID int64
	}
)

func (a *syncNodeHealthHistoryActivities) fetchRemoteNodeHealthHistory(ctx context.Context, args fetchRemoteNodeHealthHistoryArgs) (*fetchRemoteNodeHealthHistoryResult, error) {
	baseURL := a.config.SyncNodeHealthHistoryBaseURL
	if baseURL == "" {
		return nil, fmt.Errorf("SyncNodeHealthHistoryBaseURL is not configured")
	}

	url := baseURL + nodeHealthHistoryPath + "?offsetId=" + strconv.FormatInt(args.OffsetID, 10) + "&limit=" + strconv.Itoa(args.Limit)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	sourceTenantUUID := a.config.SyncNodeHealthHistorySourceTenantUUID
	if sourceTenantUUID == "" {
		sourceTenantUUID = tenant.DefaultTenantUUID.String()
	}
	req.Header.Set(router.TenantHeader, sourceTenantUUID)

	resp, err := a.syncHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch node health history from %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d from %s", resp.StatusCode, url)
	}

	var body results.NodeHealthHistoryResponse
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("failed to decode node health history response: %w", err)
	}

	return &fetchRemoteNodeHealthHistoryResult{Records: body.Data, NextOffsetID: body.NextOffsetID}, nil
}

func (m *Module) SyncNodeHealthHistoryWorkflow(ctx workflow.Context) error {
	logger := workflow.GetLogger(ctx)

	// Short-circuit when the feature is disabled or config is missing. A stale
	// schedule from a previously-enabled state may still fire briefly before
	// the loader's reconciler prunes it (~3 min window); making the firing a
	// no-op keeps that window inert. The nil-config branch defends against
	// stale Module references that might outlive a per-tenant teardown under
	// the dynamic loader.
	if m.config == nil || !m.config.SyncNodeHealthHistoryEnabled {
		logger.Info("sync_node_health_history disabled; workflow short-circuiting")
		return nil
	}

	logger.Info("Starting sync_node_health_history")

	// Step 1: Get the high-water mark from screentest_node_health
	maxIDResult, err := m.getMaxNodeHealthHistoryIDFn(ctx, getMaxNodeHealthHistoryIDArgs{}).Get(ctx)
	if err != nil {
		return fmt.Errorf("failed to get max node health history id: %w", err)
	}
	offsetID := maxIDResult.MaxID
	logger.Info("Fetched max node health history id", "offset_id", offsetID)

	// Step 2: Fetch all new history entries, paginating until exhausted
	var allRecords []*results.NodeHealthHistory
	for {
		historyResult, fetchErr := m.fetchRemoteNodeHealthHistoryFn(ctx, fetchRemoteNodeHealthHistoryArgs{
			OffsetID: offsetID,
			Limit:    syncNodeHealthHistoryPageLimit,
		}).Get(ctx)
		if fetchErr != nil {
			return fmt.Errorf("failed to fetch node health history after id %d: %w", offsetID, fetchErr)
		}

		if len(historyResult.Records) == 0 {
			logger.Info("Reached end of node health history")
			break
		}

		logger.Info("Fetched node health history", "records", len(historyResult.Records), "next_offset_id", historyResult.NextOffsetID)
		allRecords = append(allRecords, historyResult.Records...)
		offsetID = historyResult.NextOffsetID

		if len(historyResult.Records) < syncNodeHealthHistoryPageLimit {
			logger.Info("Reached end of node health history")
			break
		}
	}

	// Step 3: Normalize — keep only the record with the max id per datacenter_node_id.
	// Records are ordered by id ASC, so the last occurrence per node wins.
	latestByNode := make(map[string]*results.NodeHealthHistory, len(allRecords))
	for _, r := range allRecords {
		latestByNode[r.DatacenterNodeID] = r
	}

	logger.Info("Fetched node health history",
		"total_fetched", len(allRecords),
		"unique_nodes", len(latestByNode),
		"last_id", offsetID,
	)

	// Step 4: Persist — delete resets, upsert everything else.
	if len(latestByNode) > 0 {
		normalized := make([]*results.NodeHealthHistory, 0, len(latestByNode))
		for _, key := range workflow.DeterministicKeys(latestByNode) {
			normalized = append(normalized, latestByNode[key])
		}

		if _, upsertErr := m.upsertNodeHealthFn(ctx, upsertNodeHealthArgs{Records: normalized}).Get(ctx); upsertErr != nil {
			return fmt.Errorf("failed to upsert node health: %w", upsertErr)
		}
	}

	logger.Info("Completed sync_node_health_history", "persisted_nodes", len(latestByNode))
	return nil
}
