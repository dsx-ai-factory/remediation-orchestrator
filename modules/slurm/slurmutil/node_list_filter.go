// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurmutil

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// NodeListFilterDescription should be used as the UI tooltip description anywhere we support this filtering syntax.
const NodeListFilterDescription = "Supports SLURM syntax, e.g. node[001-003]"

const (
	// MaxNodeListExpansion is the maximum number of nodes any expression can
	// expand do (whether or not any matching hosts actually exist). In SQL
	// these expressions turn into `ILIKE ANY(...)` queries, so this threshold
	// should be kept low enough for that to perform reasonably.
	MaxNodeListExpansion = 8000
)

// NodeListExpansionError is returned when a NodeList expression would expand to more nodes than the configured limit.
type NodeListExpansionError struct {
	Limit int
}

func (e *NodeListExpansionError) Error() string {
	return fmt.Sprintf("node list expansion exceeds limit (%d)", e.Limit)
}

// UserDisplayMessage returns the message that should be shown in the UI when
// this error occurs so that the user can adjust their input.
func (e *NodeListExpansionError) DisplayMessage() string {
	return fmt.Sprintf("Filter expands to too many hostnames (limit %d). Try a narrower range.", e.Limit)
}

// NodeListFilter provides matching against SLURM node list expressions.
// Both Matches (in-memory) and SQLCondition (database) use the same semantics:
// case-insensitive substring matching against each expanded value.
type NodeListFilter struct {
	expanded []string // lowercased expanded values
}

// NewNodeListFilter creates a NodeListFilter from a filter expression.
// An empty or whitespace-only filter matches all values.
func NewNodeListFilter(filter string) (*NodeListFilter, error) {
	if strings.ContainsAny(filter, "[,") {
		seq, err := EnumerateNodeList(filter)
		if err == nil {
			nf := &NodeListFilter{}
			for val := range seq {
				if len(nf.expanded) == MaxNodeListExpansion {
					return nil, &NodeListExpansionError{Limit: MaxNodeListExpansion}
				}
				nf.expanded = append(nf.expanded, strings.ToLower(val))
			}
			return nf, nil
		}
	}
	trimmed := strings.ToLower(strings.TrimSpace(filter))
	if trimmed == "" {
		return &NodeListFilter{}, nil
	}
	return &NodeListFilter{expanded: []string{trimmed}}, nil
}

// MarshalJSON persists the expanded values so the filter survives serialization
// (e.g. as a Temporal activity argument). The sole field is unexported, so without
// this the encoding/json default would drop it and the filter would silently match
// everything on the far side of the boundary. The receiver is a value so the
// marshaler is honored even when a NodeListFilter is marshaled by value (a
// pointer-receiver method is skipped for non-addressable values).
func (nf NodeListFilter) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Expanded []string `json:"expanded,omitempty"`
	}{Expanded: nf.expanded})
}

// UnmarshalJSON rehydrates the expanded values written by MarshalJSON.
func (nf *NodeListFilter) UnmarshalJSON(data []byte) error {
	var v struct {
		Expanded []string `json:"expanded,omitempty"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	nf.expanded = v.Expanded
	return nil
}

// Matches returns true if the given value matches the filter (case-insensitive substring).
func (nf *NodeListFilter) Matches(value string) bool {
	if nf == nil || len(nf.expanded) == 0 {
		return true
	}
	valueLower := strings.ToLower(value)
	for _, pattern := range nf.expanded {
		if strings.Contains(valueLower, pattern) {
			return true
		}
	}
	return false
}

// SQLCondition returns a SQL WHERE condition and parameter map for the filter.
// The generated SQL uses ILIKE with %pattern% wildcards, matching the same
// case-insensitive substring semantics as Matches().
// A nil/empty filter returns "TRUE" so callers can always AND the result.
func (nf *NodeListFilter) SQLCondition(column, paramName string) (string, pgx.NamedArgs) {
	if nf == nil || len(nf.expanded) == 0 {
		return "TRUE", nil
	}
	patterns := make([]string, len(nf.expanded))
	for i, v := range nf.expanded {
		patterns[i] = "%" + v + "%"
	}
	condition := column + " ILIKE "
	var arg any
	if len(patterns) == 1 {
		condition += "@" + paramName
		arg = patterns[0]
	} else {
		condition += "ANY(@" + paramName + ")"
		arg = patterns
	}
	return condition, pgx.NamedArgs{paramName: arg}
}
