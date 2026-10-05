// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"crypto/sha256"
	"encoding/hex"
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

func ContentsToHash(contents string) string {
	hasher := sha256.New()
	hasher.Write([]byte(contents))
	contentsHash := hex.EncodeToString(hasher.Sum(nil))
	return contentsHash
}
