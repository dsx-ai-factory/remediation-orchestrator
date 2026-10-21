// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasim

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
)

// handleAssetsWorkspace routes /jsm/assets/workspace/{workspaceID}/v1/object/...
func (s *JiraSimulator) handleAssetsWorkspace(w http.ResponseWriter, r *http.Request) {
	// Strip prefix; remaining: {workspaceID}/v1/object/aql or {workspaceID}/v1/object/{id}
	path := strings.TrimPrefix(r.URL.Path, "/jsm/assets/workspace/")
	parts := strings.SplitN(path, "/", 4)
	if len(parts) < 4 || parts[1] != "v1" || parts[2] != "object" {
		http.NotFound(w, r)
		return
	}
	workspaceID := parts[0]
	last := parts[3]

	if last == "aql" && r.Method == http.MethodPost {
		s.handleAssetsFilter(w, r, workspaceID)
		return
	}
	if r.Method == http.MethodGet {
		s.handleAssetsGet(w, r, workspaceID, last)
		return
	}
	http.NotFound(w, r)
}

func (s *JiraSimulator) handleAssetsFilter(w http.ResponseWriter, r *http.Request, workspaceID string) {
	var body struct {
		AQL string `json:"qlQuery"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	objects := s.getAssetObjects(workspaceID)
	filtered, err := filterAssets(body.AQL, objects)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result := &models.ObjectListResultScheme{
		StartAt:    0,
		MaxResults: 200,
		Total:      len(filtered),
		IsLast:     true,
		Values:     filtered,
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (s *JiraSimulator) handleAssetsGet(w http.ResponseWriter, r *http.Request, workspaceID, objectID string) {
	obj := s.getAssetObject(workspaceID, objectID)
	if obj == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(obj.scheme)
}
