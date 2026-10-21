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
	"strings"

	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
)

// assetObject holds a seeded assets object with attribute lookup indexed by uppercase name.
type assetObject struct {
	scheme     *models.ObjectScheme
	attributes map[string]*models.ObjectTypeAttributeScheme // uppercase name -> type schema
}

// SeedAssets adds objects to the in-memory assets store for the given workspace.
func (s *JiraSimulator) SeedAssets(workspaceID string, objects []*models.ObjectScheme) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.assets == nil {
		s.assets = make(map[string]map[string]*assetObject)
	}
	ws := s.assets[workspaceID]
	if ws == nil {
		ws = make(map[string]*assetObject)
		s.assets[workspaceID] = ws
	}
	for _, o := range objects {
		attrs := make(map[string]*models.ObjectTypeAttributeScheme, len(o.Attributes))
		for _, a := range o.Attributes {
			if a.ObjectTypeAttribute != nil && a.ObjectTypeAttribute.Name != "" {
				attrs[strings.ToUpper(a.ObjectTypeAttribute.Name)] = a.ObjectTypeAttribute
			}
		}
		ws[o.ID] = &assetObject{scheme: o, attributes: attrs}
	}
}

func (s *JiraSimulator) getAssetObjects(workspaceID string) []*assetObject {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ws := s.assets[workspaceID]
	objs := make([]*assetObject, 0, len(ws))
	for _, o := range ws {
		objs = append(objs, o)
	}
	return objs
}

func (s *JiraSimulator) getAssetObject(workspaceID, objectID string) *assetObject {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.assets == nil {
		return nil
	}
	return s.assets[workspaceID][objectID]
}
