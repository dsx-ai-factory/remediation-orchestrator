// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package userpreference

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// authorizedMux keeps route enforcement available without importing authz, whose
// error-page rendering depends on user preferences through htmlutil.
type authorizedMux interface {
	HandleFunc(pattern, scope string, handler http.HandlerFunc)
	IsEnforced() bool
}

const maxRequestBytes = 64 << 10

// Server scopes preference access to the request identity so clients cannot
// select another user's preferences through API parameters.
type Server struct {
	store          *Store
	allowAnonymous bool
}

// NewServer requires a store because accepting preference changes without
// persistence would lose them on the next render.
func NewServer(preferenceStore *Store) (*Server, error) {
	if preferenceStore == nil {
		return nil, errors.New("userpreference: nil store")
	}
	return &Server{store: preferenceStore}, nil
}

// RegisterRoutes applies the user-preferences scope to every operation.
// When enforcement is disabled, anonymous requests use the development identity
// so local preference saves match the identity used by server-rendered reads.
func (s *Server) RegisterRoutes(mux authorizedMux) {
	s.allowAnonymous = !mux.IsEnforced()
	mux.HandleFunc("GET /api/v1/preferences/{kind}/{key}", rbac.ScopeUserPreferences, s.get)
	mux.HandleFunc("PUT /api/v1/preferences/{kind}/{key}", rbac.ScopeUserPreferences, s.put)
	mux.HandleFunc("DELETE /api/v1/preferences/{kind}/{key}", rbac.ScopeUserPreferences, s.delete)
}

func (s *Server) identity(w http.ResponseWriter, r *http.Request) (string, bool) {
	if userID := token.UserIDFromContext(r.Context()); userID != "" {
		return userID, true
	}
	if s.allowAnonymous {
		return UserIDFromRequest(r), true
	}
	http.Error(w, "Unauthorized", http.StatusUnauthorized)
	return "", false
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	userID, ok := s.identity(w, r)
	if !ok {
		return
	}
	kind, key, valid := preferencePath(w, r)
	if !valid {
		return
	}
	document, found, err := s.store.Load(r.Context(), userID, kind, key)
	if err != nil {
		slog.Error("failed to load user preferences", "error", err)
		http.Error(w, "Failed to load user preferences", http.StatusInternalServerError)
		return
	}
	if !found {
		http.Error(w, "User preferences not found", http.StatusNotFound)
		return
	}
	w.Header().Set("X-Preference-Revision", strconv.FormatInt(document.Revision, 10))
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(document.Value); err != nil {
		slog.Error("failed to write user preferences response", "error", err)
	}
}

func (s *Server) put(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.identity(w, r)
	if !ok {
		return
	}
	kind, key, valid := preferencePath(w, r)
	if !valid {
		return
	}
	mediaType, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaErr != nil || mediaType != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	decoder := json.NewDecoder(r.Body)
	var preferences json.RawMessage
	if err := decoder.Decode(&preferences); err != nil {
		http.Error(w, "Invalid user preferences JSON", http.StatusBadRequest)
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		http.Error(w, "Invalid user preferences JSON", http.StatusBadRequest)
		return
	}
	if err := Validate(kind, key, preferences); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	revision, err := strconv.ParseInt(r.Header.Get("X-Preference-Revision"), 10, 64)
	if err != nil || revision <= 0 || revision > MaxRevision {
		http.Error(w, "Invalid preference revision", http.StatusBadRequest)
		return
	}
	if err := s.store.Save(r.Context(), userID, kind, key, Document{Value: preferences, Revision: revision}); err != nil {
		if errors.Is(err, ErrStaleRevision) {
			http.Error(w, "Preference revision is no longer current", http.StatusConflict)
			return
		}
		slog.Error("failed to save user preferences", "error", err)
		http.Error(w, "Failed to save user preferences", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.identity(w, r)
	if !ok {
		return
	}
	kind, key, valid := preferencePath(w, r)
	if !valid {
		return
	}
	if err := s.store.Delete(r.Context(), userID, kind, key); err != nil {
		slog.Error("failed to delete user preferences", "error", err)
		http.Error(w, "Failed to delete user preferences", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func preferencePath(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	kind, key := r.PathValue("kind"), r.PathValue("key")
	if err := ValidateKind(kind); err != nil {
		http.Error(w, "Unknown preference kind", http.StatusNotFound)
		return "", "", false
	}
	if err := ValidateKey(key); err != nil {
		http.Error(w, "Invalid preference key", http.StatusBadRequest)
		return "", "", false
	}
	return kind, key, true
}
