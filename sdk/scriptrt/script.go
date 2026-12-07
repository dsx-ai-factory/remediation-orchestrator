// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptrt

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Script represents a single script in the system.
type Script struct {
	ID             uuid.UUID  `json:"id"`                    // Unique identifier of the script
	CreatedAt      time.Time  `json:"created_at"`            // Creation timestamp
	Name           string     `json:"name"`                  // Name of the script
	Contents       string     `json:"contents"`              // Script content
	ContentsSHA256 string     `json:"contents_sha256"`       // SHA256 hash of the script content
	Tags           []string   `json:"tags"`                  // Tags for the script
	ArchivedAt     *time.Time `json:"archived_at,omitempty"` // Archived timestamp
	CreatedBy      string     `json:"created_by,omitempty"`  // User who created the script (empty if unknown)
	ArchivedBy     string     `json:"archived_by,omitempty"` // User who archived/deleted the script (empty if unknown)
	TenantUUID     uuid.UUID  `json:"tenant_uuid"`           // Tenant that owns this script
} //@name Script

// UnmarshalJSON decodes a script as the default decoder does, then shares its
// Contents with earlier decodes of the same text for the same tenant. Workflow
// runs get their scripts as decoded activity results, so the cached runs of one
// script hold one copy of its text. The wire format does not change, and each
// decode keeps its own Script and metadata.
func (s *Script) UnmarshalJSON(data []byte) error {
	type plainScript Script
	if err := json.Unmarshal(data, (*plainScript)(s)); err != nil {
		return err
	}
	s.Contents = sharedSources.intern(s.TenantUUID, s.Contents)
	return nil
}

func ContentsToHash(contents string) string {
	hasher := sha256.New()
	hasher.Write([]byte(contents))
	contentsHash := hex.EncodeToString(hasher.Sum(nil))
	return contentsHash
}
