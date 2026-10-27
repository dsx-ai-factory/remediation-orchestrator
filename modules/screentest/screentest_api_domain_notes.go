// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/domainnotes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

// maxDomainNoteLength is a generous safety limit on a shared free-text note,
// guarding against runaway payloads rather than constraining real notes.
const maxDomainNoteLength = 10000

// maxDomainNameLength bounds the domain a note is keyed on. Topology domain
// names are short, so anything longer is malformed input.
const maxDomainNameLength = 255

// maxDomainNoteRequestBytes caps the POST body so the JSON decode can't read an
// unbounded payload before the per-field length checks run. It sits well above
// maxDomainNoteLength to leave room for JSON escaping of a max-length note; the
// goal is bounding ingestion, not restating the note cap.
const maxDomainNoteRequestBytes = 64 << 10 // 64KB

// domainNoteRequest is the JSON body for POST /api/v1/screen-test/domain-notes.
type domainNoteRequest struct {
	Domain string `json:"domain"`
	Note   string `json:"note"`
}

// handleGetDomainNote handles GET /api/v1/screen-test/domain-notes?domain=X and
// returns the shared note for one domain (empty note when none exists).
func (m *Module) handleGetDomainNote(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	domain := strings.TrimSpace(r.URL.Query().Get("domain"))
	if domain == "" {
		http.Error(w, "domain query parameter is required", http.StatusBadRequest)
		return
	}
	if len(domain) > maxDomainNameLength {
		http.Error(w, fmt.Sprintf("domain cannot exceed %d characters", maxDomainNameLength), http.StatusBadRequest)
		return
	}

	notes, err := domainnotes.GetForDomains(ctx, m.pool, []string{domain})
	if err != nil {
		slog.ErrorContext(ctx, "failed to get domain note", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	resp := domainnotes.DomainNote{DomainName: domain}
	if note := notes[domain]; note != nil {
		resp = *note
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp) //nolint:errcheck
}

// handleUpsertDomainNote handles POST /api/v1/screen-test/domain-notes, writing
// the shared note for a domain. An empty note clears any existing note.
func (m *Module) handleUpsertDomainNote(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	updatedBy := router.UserFromRequest(r)

	r.Body = http.MaxBytesReader(w, r.Body, maxDomainNoteRequestBytes)

	var req domainNoteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	req.Domain = strings.TrimSpace(req.Domain)
	if req.Domain == "" {
		http.Error(w, "domain is required", http.StatusBadRequest)
		return
	}
	if len(req.Domain) > maxDomainNameLength {
		http.Error(w, fmt.Sprintf("domain cannot exceed %d characters", maxDomainNameLength), http.StatusBadRequest)
		return
	}

	note := strings.TrimSpace(req.Note)
	if len(note) > maxDomainNoteLength {
		http.Error(w, fmt.Sprintf("note cannot exceed %d characters", maxDomainNoteLength), http.StatusBadRequest)
		return
	}

	// A blank note means the operator cleared the field; drop the row so the
	// domain reads as un-annotated rather than holding an empty string.
	if note == "" {
		if err := domainnotes.Delete(ctx, m.pool, req.Domain); err != nil {
			slog.ErrorContext(ctx, "failed to delete domain note", "error", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if err := domainnotes.Upsert(ctx, m.pool, req.Domain, note, updatedBy); err != nil {
		slog.ErrorContext(ctx, "failed to upsert domain note", "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
