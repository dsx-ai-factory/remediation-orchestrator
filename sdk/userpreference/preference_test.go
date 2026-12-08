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
	if _, found, err := preferenceStore.Load(ctx, "alice@example.com", "table", "pinned-pages"); err != nil || found {
		t.Fatalf("initial Load found = %t, error = %v", found, err)
	}
	if err := preferenceStore.Save(ctx, "alice@example.com", "table", "pinned-pages", empty); err != nil {
		t.Fatal(err)
	}
	if document, found, err := preferenceStore.Load(ctx, "alice@example.com", "table", "pinned-pages"); err != nil || !found || document.Revision != 1 {
		t.Fatalf("Load saved empty document = (%+v, %t, %v)", document, found, err)
	}
	for _, key := range []struct{ user, kind, key string }{
		{"bob@example.com", "table", "pinned-pages"},
		{"alice@example.com", "table", "monitor"},
	} {
		if _, found, err := preferenceStore.Load(ctx, key.user, key.kind, key.key); err != nil || found {
			t.Fatalf("Load(%+v) found = %t, error = %v", key, found, err)
		}
	}
	// A second kind with the same key must not share the table document.
	if err := preferenceStore.Save(ctx, "alice@example.com", "navigation", "pinned-pages", Document{Value: json.RawMessage(`{"formatVersion":1,"pins":["/history"]}`), Revision: 1}); err != nil {
		t.Fatal(err)
	}
	newer := Document{Value: json.RawMessage(`{"formatVersion":1,"columns":{"hostname":{"visible":false}}}`), Revision: 3}
	if err := preferenceStore.Save(ctx, "alice@example.com", "table", "pinned-pages", newer); err != nil {
		t.Fatal(err)
	}
	for _, revision := range []int64{1, 2, 3} {
		empty.Revision = revision
		if err := preferenceStore.Save(ctx, "alice@example.com", "table", "pinned-pages", empty); !errors.Is(err, ErrStaleRevision) {
			t.Fatalf("late revision %d error = %v, want ErrStaleRevision", revision, err)
		}
	}
	document, found, err := preferenceStore.Load(ctx, "alice@example.com", "table", "pinned-pages")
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
	if err := preferenceStore.Delete(ctx, "alice@example.com", "table", "pinned-pages"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := preferenceStore.Load(ctx, "alice@example.com", "table", "pinned-pages"); err != nil || found {
		t.Fatalf("Load after Delete found = %t, error = %v", found, err)
	}
	if _, found, err := preferenceStore.Load(ctx, "alice@example.com", "navigation", "pinned-pages"); err != nil || !found {
		t.Fatalf("Delete affected other kind: found = %t, error = %v", found, err)
	}
}

func TestLoadTableForRequestRequiresStore(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/history", nil)
	if pins, err := NavigationForContext(request.Context()); pins != nil || err != nil {
		t.Fatalf("navigation without store = (%+v, %v)", pins, err)
	}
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
		pins, err := NavigationForContext(r.Context())
		if err != nil || pins == nil || pins.Revision != 0 || string(pins.Value) != `{"formatVersion":1,"pins":[]}` {
			t.Fatalf("initial navigation = (%+v, %v)", pins, err)
		}
		value := json.RawMessage(`{"formatVersion":1,"pins":["/history"]}`)
		if saveErr := preferenceStore.Save(r.Context(), "alice@example.com", "navigation", "pinned-pages", Document{Value: value, Revision: 3}); saveErr != nil {
			t.Fatal(saveErr)
		}
		pins, err = NavigationForContext(r.Context())
		if err != nil || pins == nil || pins.Revision != 3 {
			t.Fatalf("saved navigation = (%+v, %v)", pins, err)
		}
		anonymous, err := NavigationForContext(context.WithValue(context.Background(), storeContextKey{}, preferenceStore))
		if err != nil || anonymous == nil || anonymous.Revision != 0 {
			t.Fatalf("another user's navigation = (%+v, %v)", anonymous, err)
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

func TestNavigationLayoutDefaultsAndIsolation(t *testing.T) {
	preferenceStore, setupErr := NewStore(dbtest.NewMaestroTestDB(t))
	if setupErr != nil {
		t.Fatal(setupErr)
	}
	ctx := context.WithValue(t.Context(), storeContextKey{}, preferenceStore)
	ctx = token.ContextWithClaims(ctx, &token.Claims{Email: "alice@example.com"})
	for _, emptyContext := range []context.Context{t.Context(), ctx} {
		document, err := NavigationLayoutForContext(emptyContext)
		if err != nil || document.Revision != 0 || string(document.Value) != `{"formatVersion":1,"position":"side"}` {
			t.Fatalf("default layout = (%+v, %v)", document, err)
		}
	}
	pins := Document{Value: json.RawMessage(`{"formatVersion":1,"pins":["/history"]}`), Revision: 1}
	if err := preferenceStore.Save(ctx, "alice@example.com", "navigation", "pinned-pages", pins); err != nil {
		t.Fatal(err)
	}
	layout := Document{Value: json.RawMessage(`{"formatVersion":1,"position":"top"}`), Revision: 1}
	if err := preferenceStore.Save(ctx, "alice@example.com", "navigation", "layout", layout); err != nil {
		t.Fatal(err)
	}
	document, err := NavigationLayoutForContext(ctx)
	if err != nil || document.Revision != 1 {
		t.Fatalf("saved layout = (%+v, %v)", document, err)
	}
	var preferences NavigationLayoutPreferences
	if err = json.Unmarshal(document.Value, &preferences); err != nil {
		t.Fatal(err)
	}
	if preferences.Position != "top" {
		t.Errorf("saved position = %s, want top", preferences.Position)
	}
	storedPins, err := NavigationForContext(ctx)
	if err != nil || storedPins == nil || storedPins.Revision != 1 {
		t.Fatalf("pins after saving layout = (%+v, %v)", storedPins, err)
	}
	var pinned NavigationPreferences
	if err = json.Unmarshal(storedPins.Value, &pinned); err != nil {
		t.Fatal(err)
	}
	if len(pinned.Pins) != 1 || pinned.Pins[0] != "/history" {
		t.Errorf("layout changed pinned pages: %s", storedPins.Value)
	}
	otherContext := token.ContextWithClaims(ctx, &token.Claims{Email: "bob@example.com"})
	other, err := NavigationLayoutForContext(otherContext)
	if err != nil || other.Revision != 0 || string(other.Value) != `{"formatVersion":1,"position":"side"}` {
		t.Errorf("another user's layout = (%+v, %v)", other, err)
	}
}

func TestNavigationResetPreservesRevisionOrdering(t *testing.T) {
	preferenceStore, err := NewStore(dbtest.NewMaestroTestDB(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	for _, tc := range []struct{ key, initial string }{
		{"pinned-pages", `{"formatVersion":1,"pins":["/history"]}`},
		{"layout", `{"formatVersion":1,"position":"top"}`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			initial := Document{Value: json.RawMessage(tc.initial), Revision: 3}
			if err := preferenceStore.Save(ctx, "alice@example.com", "navigation", tc.key, initial); err != nil {
				t.Fatal(err)
			}
			if err := preferenceStore.Delete(ctx, "alice@example.com", "navigation", tc.key); err != nil {
				t.Fatal(err)
			}
			reset, found, err := preferenceStore.Load(ctx, "alice@example.com", "navigation", tc.key)
			if err != nil || !found || reset.Revision != 4 {
				t.Fatalf("reset = %+v, found = %v, err = %v", reset, found, err)
			}
			var defaults struct {
				Pins     []string
				Position string
			}
			if err := json.Unmarshal(reset.Value, &defaults); err != nil {
				t.Fatal(err)
			}
			if tc.key == "layout" && defaults.Position != "side" {
				t.Errorf("reset position = %q", defaults.Position)
			}
			if tc.key == "pinned-pages" && (defaults.Pins == nil || len(defaults.Pins) != 0) {
				t.Errorf("reset pins = %v", defaults.Pins)
			}
			newer := initial
			newer.Revision = 5
			if err := preferenceStore.Save(ctx, "alice@example.com", "navigation", tc.key, newer); err != nil {
				t.Fatal(err)
			}
			stale := initial
			stale.Revision = 4
			if err := preferenceStore.Save(ctx, "alice@example.com", "navigation", tc.key, stale); !errors.Is(err, ErrStaleRevision) {
				t.Errorf("stale save after reset = %v", err)
			}
		})
	}
}
