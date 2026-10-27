// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nicorest

import (
	"encoding/json"
	"fmt"
)

// PaginationMetadata describes a returned NICo REST page.
// Its integer fields retain their types across Temporal serialization.
type PaginationMetadata struct {
	PageNumber int64   `json:"page_number"`
	PageSize   int64   `json:"page_size"`
	Total      int64   `json:"total"`
	OrderBy    *string `json:"order_by"`
	HasNext    bool    `json:"has_next"`
}

// NewPaginationMetadataFromHeader parses NICo's X-Pagination response header.
// It validates the returned values and derives whether another page exists.
func NewPaginationMetadataFromHeader(value string) (*PaginationMetadata, error) {
	var page struct {
		PageNumber int64   `json:"pageNumber"`
		PageSize   int64   `json:"pageSize"`
		Total      int64   `json:"total"`
		OrderBy    *string `json:"orderBy"`
	}

	if err := json.Unmarshal([]byte(value), &page); err != nil {
		return nil, fmt.Errorf("missing or invalid X-Pagination header: %w", err)
	}
	if page.PageNumber < 1 || page.PageSize < 1 || page.Total < 0 {
		return nil, fmt.Errorf("invalid X-Pagination values")
	}

	hasNext := page.Total > 0 && page.PageNumber < (page.Total-1)/page.PageSize+1
	return &PaginationMetadata{
		PageNumber: page.PageNumber,
		PageSize:   page.PageSize,
		Total:      page.Total,
		OrderBy:    page.OrderBy,
		HasNext:    hasNext,
	}, nil
}

// AsRecordFields converts metadata to the fields of a generated pagination record.
// A nil receiver returns nil; absent ordering becomes a nil field value.
func (p *PaginationMetadata) AsRecordFields() map[string]any {
	if p == nil {
		return nil
	}

	var orderBy any
	if p.OrderBy != nil {
		orderBy = *p.OrderBy
	}

	return map[string]any{
		"page_number": p.PageNumber,
		"page_size":   p.PageSize,
		"total":       p.Total,
		"order_by":    orderBy,
		"has_next":    p.HasNext,
	}
}
