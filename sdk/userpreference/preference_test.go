// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package userpreference

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestStoreIsolationAndRevisionOrdering(t *testing.T) {
	preferenceStore, setupErr := NewStore(dbtest.NewMaestroTestDB(t))
	if setupErr != nil {
		t.Fatal(setupErr)
	}
	ctx := t.Context()
	empty := Document{Value: json.RawMessage(`{"formatVersion":1,"columns":{}}`), Revision: 1}
	if _, found, err := preferenceStore.Load(ctx, "alice@example.com", "table", "history"); err != nil || found {
		t.Fatalf("initial Load found = %t, error = %v", found, err)
	}
	if err := preferenceStore.Save(ctx, "alice@example.com", "table", "history", empty); err != nil {
		t.Fatal(err)
	}
	if document, found, err := preferenceStore.Load(ctx, "alice@example.com", "table", "history"); err != nil || !found || document.Revision != 1 {
		t.Fatalf("Load saved empty document = (%+v, %t, %v)", document, found, err)
	}
	for _, key := range []struct{ user, kind, key string }{
		{"bob@example.com", "table", "history"},
		{"alice@example.com", "table", "monitor"},
	} {
		if _, found, err := preferenceStore.Load(ctx, key.user, key.kind, key.key); err != nil || found {
			t.Fatalf("Load(%+v) found = %t, error = %v", key, found, err)
		}
	}
	// A second kind with the same key must not share the table document.
	kinds["test"] = func(data json.RawMessage) error { return nil }
	t.Cleanup(func() { delete(kinds, "test") })
	if err := preferenceStore.Save(ctx, "alice@example.com", "test", "history", Document{Value: json.RawMessage(`{"theme":"dark"}`), Revision: 1}); err != nil {
		t.Fatal(err)
	}
	newer := Document{Value: json.RawMessage(`{"formatVersion":1,"columns":{"hostname":{"visible":false}}}`), Revision: 3}
	if err := preferenceStore.Save(ctx, "alice@example.com", "table", "history", newer); err != nil {
		t.Fatal(err)
	}
	for _, revision := range []int64{1, 2, 3} {
		empty.Revision = revision
		if err := preferenceStore.Save(ctx, "alice@example.com", "table", "history", empty); !errors.Is(err, ErrStaleRevision) {
			t.Fatalf("late revision %d error = %v, want ErrStaleRevision", revision, err)
		}
	}
	document, found, err := preferenceStore.Load(ctx, "alice@example.com", "table", "history")
	if err != nil || !found || document.Revision != 3 {
		t.Fatalf("newest Load = (%+v, %t, %v)", document, found, err)
	}
	var preferences TablePreferences
	if err := json.Unmarshal(document.Value, &preferences); err != nil {
		t.Fatal(err)
	}
	if preferences.Columns["hostname"].Visible == nil || *preferences.Columns["hostname"].Visible {
		t.Errorf("late write replaced newer columns: %s", document.Value)
	}
	if err := preferenceStore.Delete(ctx, "alice@example.com", "table", "history"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := preferenceStore.Load(ctx, "alice@example.com", "table", "history"); err != nil || found {
		t.Fatalf("Load after Delete found = %t, error = %v", found, err)
	}
	if _, found, err := preferenceStore.Load(ctx, "alice@example.com", "test", "history"); err != nil || !found {
		t.Fatalf("Delete affected other kind: found = %t, error = %v", found, err)
	}
}

func TestLoadTableForRequestRequiresStore(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/history", nil)
	if EnabledForRequest(request) {
		t.Fatal("request unexpectedly has a preference store")
	}
	if _, _, err := LoadTableForRequest(request, "history"); err == nil {
		t.Fatal("missing store returned no error")
	}
	preferenceStore, setupErr := NewStore(dbtest.NewMaestroTestDB(t))
	if setupErr != nil {
		t.Fatal(setupErr)
	}
	request = request.WithContext(token.ContextWithClaims(context.Background(), &token.Claims{Email: "alice@example.com"}))
	if err := preferenceStore.Save(t.Context(), "alice@example.com", "table", "history", Document{Value: json.RawMessage(`{"formatVersion":1,"columns":{}}`), Revision: 7}); err != nil {
		t.Fatal(err)
	}
	handler, err := WithStore(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !EnabledForRequest(r) {
			t.Error("WithStore did not inject a store")
			return
		}
		preferences, found, err := LoadTableForRequest(r, "history")
		if err != nil || !found || preferences.Revision != 7 {
			t.Errorf("LoadTableForRequest = (%+v, %t, %v)", preferences, found, err)
		}
	}), preferenceStore)
	if err != nil {
		t.Fatal(err)
	}
	handler.ServeHTTP(httptest.NewRecorder(), request)
}

func TestSetupErrors(t *testing.T) {
	if _, err := NewStore(nil); err == nil {
		t.Error("NewStore(nil) did not return an error")
	}
	if _, err := WithStore(http.NotFoundHandler(), nil); err == nil {
		t.Error("WithStore(nil) did not return an error")
	}
}
