// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"strings"
)

const contentHashPrefix = "sha256:"

// MaxDocumentIDBytes is the receiver's limit for document and correlation IDs.
const MaxDocumentIDBytes = 256

// DocumentIdentity lets publication confirm the receiver stored the exact
// document inspected inside an activity, without reading its bytes in a workflow.
type DocumentIdentity struct {
	ID          string
	ContentHash string
}

// ValidDocumentID applies the receiver's shared document ID constraints to
// documents and receipts: a non-empty string of at most 256 bytes without NUL.
func ValidDocumentID(id string) bool {
	return id != "" && len(id) <= MaxDocumentIDBytes && !strings.ContainsRune(id, '\x00')
}

// ValidContentHash recognizes the canonical SHA-256 digest format shared by
// document preparation and receiver acknowledgements.
func ValidContentHash(hash string) bool {
	if len(hash) != len(contentHashPrefix)+2*sha256.Size || !strings.HasPrefix(hash, contentHashPrefix) {
		return false
	}
	for _, digit := range hash[len(contentHashPrefix):] {
		if (digit < '0' || digit > '9') && (digit < 'a' || digit > 'f') {
			return false
		}
	}
	return true
}

// DocumentHash returns a canonical JSON document's SHA-256 digest in the format
// expected by result-store documents and acknowledgements.
func DocumentHash(data []byte) (string, error) {
	// Decode first so out-of-range numbers are rejected, not saturated by canonicalization.
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return "", err
	}
	canonical := jsontext.Value(data).Clone()
	if err := canonical.Canonicalize(); err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return contentHashPrefix + hex.EncodeToString(sum[:]), nil
}
