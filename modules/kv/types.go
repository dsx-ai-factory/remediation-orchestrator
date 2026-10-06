// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kv

import (
	"encoding/json"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// Values returned by get and list use any so Starlark receives native values
// without calling json.decode. JSON numbers become float64, so integers above
// 2^53 may lose precision.

// GetArgs identifies a single value to read.
type GetArgs struct {
	Collection string
	Key        string
}

// GetResult is the result of a get. Found is false when the key is absent.
// Value is the JSON-decoded value (dict, list, string, number, bool, or None).
type GetResult struct {
	Value     any       `json:"value"`
	Found     bool      `json:"found"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Attrs implements scriptrt.HasAttrs.
func (r *GetResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"value":      scriptrt.MakeStarValue("The stored value, JSON-decoded (None when not found).", r.Value),
		"found":      scriptrt.MakeStarValue("Whether a value was found for the key.", r.Found),
		"updated_at": scriptrt.MakeStarValue("When the value was last written (zero when not found).", r.UpdatedAt),
	}
}

// ExistsArgs identifies a single key to test for presence.
type ExistsArgs struct {
	Collection string
	Key        string
}

// ExistsResult reports whether a value is stored at the key.
type ExistsResult struct {
	Exists bool `json:"exists"`
}

// Attrs implements scriptrt.HasAttrs.
func (r *ExistsResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"exists": scriptrt.MakeStarValue("Whether a value is stored at the key.", r.Exists),
	}
}

// SetArgs is a single idempotent upsert.
type SetArgs struct {
	Collection string
	Key        string
	Value      json.RawMessage
}

// DeleteArgs identifies a single value to delete.
type DeleteArgs struct {
	Collection string
	Key        string
}

// OpResult is the result of a mutating operation (set/delete).
type OpResult struct {
	Success bool `json:"success"`
}

// Attrs implements scriptrt.HasAttrs.
func (r *OpResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success": scriptrt.MakeStarValue("Whether the operation succeeded.", r.Success),
	}
}

// ListArgs selects keys in a collection sharing a prefix, ordered by key.
// Limit caps the page size; a Limit of 0 (or one above the hard cap) uses the
// cap. After resumes listing strictly after a key returned by a prior page
// (the previous page's NextCursor), so callers page through large collections.
type ListArgs struct {
	Collection string
	Prefix     string
	Limit      int
	After      string
}

// ListItem is a single key/value pair from a list. Value is the JSON-decoded value.
type ListItem struct {
	Key       string    `json:"key"`
	Value     any       `json:"value"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ListResult holds one page of items in a collection matching the prefix.
// NextCursor is the key to pass as the next page's After; it is empty when the
// page reached the end.
type ListResult struct {
	Items      []ListItem `json:"items"`
	Count      int        `json:"count"`
	NextCursor string     `json:"next_cursor"`
}

// Attrs implements scriptrt.HasAttrs.
func (r *ListResult) Attrs() scriptrt.StarDict {
	items := make([]any, len(r.Items))
	for i, item := range r.Items {
		items[i] = map[string]any{
			"key":        item.Key,
			"value":      item.Value,
			"updated_at": item.UpdatedAt,
		}
	}
	return scriptrt.StarDict{
		"items":       scriptrt.MakeStarValue("List of {key, value, updated_at} entries.", items),
		"count":       scriptrt.MakeStarValue("Number of items returned in this page.", r.Count),
		"next_cursor": scriptrt.MakeStarValue("Pass as the next call's `after` to fetch the following page; empty when this is the last page.", r.NextCursor),
	}
}
