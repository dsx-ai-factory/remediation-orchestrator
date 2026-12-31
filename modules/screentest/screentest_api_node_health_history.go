// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/queryparam"
)

// DefaultNodeHealthHistoryLimit and MaxNodeHealthHistoryLimit are the default
// and the maximum of the limit parameter of
// GET /api/v1/screen-test/node-health-history.
const (
	DefaultNodeHealthHistoryLimit = 100
	MaxNodeHealthHistoryLimit     = 1000
)

// @Summary Get node health history
// @Description Returns node health history records with cursor-based pagination. Records with id > offsetId are returned, ordered by id ASC. next_offset_id is the id of the last record, or offsetId when the page is empty. has_more is true when more records exist after this page.
// @Tags screen-test
// @Produce json
// @Param offsetId query int false "Cursor: return records with id greater than this value" default(0)
// @Param limit query int false "Maximum number of records to return (1-1000)" default(100)
// @Success 200 {object} results.NodeHealthHistoryResponse
// @Failure 400 {object} httpresponse.Body "Bad Request"
// @Failure 500 {object} httpresponse.Body "Internal Server Error"
// @Failure 503 {object} httpresponse.Body "Service Unavailable"
// @Router /api/v1/screen-test/node-health-history [get]
func (m *Module) apiNodeHealthHistory(w http.ResponseWriter, r *http.Request) error {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return &httpresponse.Error{
			Status:     http.StatusBadRequest,
			Message:    "invalid query string",
			Cause:      err,
			LogMessage: "invalid node health history query string",
			LogLevel:   slog.LevelInfo,
		}
	}
	page, err := m.NodeHealthHistory(r.Context(), query)
	if err != nil {
		return err
	}
	return httpresponse.WriteJSON(w, http.StatusOK, page)
}

// NodeHealthHistoryPage is one page of node health history records.
type NodeHealthHistoryPage = results.NodeHealthHistoryResponse

// NodeHealthHistory returns one page of node health history records. The
// query parameters and errors are those of
// GET /api/v1/screen-test/node-health-history.
func (m *Module) NodeHealthHistory(ctx context.Context, query url.Values) (NodeHealthHistoryPage, error) {
	if m.resultsStore == nil {
		return NodeHealthHistoryPage{}, &httpresponse.Error{Status: http.StatusServiceUnavailable, Message: "results store not configured"}
	}

	if err := validateQueryParams(query, "offsetId", "limit"); err != nil {
		return NodeHealthHistoryPage{}, badRequest(err)
	}

	offsetID, err := nodeHealthHistoryOffsetID(query)
	if err != nil {
		return NodeHealthHistoryPage{}, badRequest(err)
	}

	limit, err := queryparam.PositiveInt(query, "limit", DefaultNodeHealthHistoryLimit, MaxNodeHealthHistoryLimit)
	if err != nil {
		return NodeHealthHistoryPage{}, badRequest(err)
	}

	// One extra row tells whether more records exist after this page.
	records, err := m.resultsStore.GetNodeHealthHistory(ctx, offsetID, limit+1)
	if err != nil {
		m.logger.Error("failed to query node health history", "error", err)
		return NodeHealthHistoryPage{}, internalError("failed to query node health history")
	}

	hasMore := len(records) > limit
	if hasMore {
		records = records[:limit]
	}
	nextOffsetID := offsetID
	if len(records) > 0 {
		nextOffsetID = records[len(records)-1].ID
	}
	if records == nil {
		records = []*results.NodeHealthHistory{}
	}

	return NodeHealthHistoryPage{Data: records, NextOffsetID: nextOffsetID, HasMore: hasMore}, nil
}

func nodeHealthHistoryOffsetID(query url.Values) (int64, error) {
	raw := strings.TrimSpace(query.Get("offsetId"))
	if raw == "" {
		return 0, nil
	}
	offsetID, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || offsetID < 0 {
		return 0, errors.New("invalid offsetId: must be a non-negative integer")
	}
	return offsetID, nil
}
