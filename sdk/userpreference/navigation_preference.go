// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package userpreference

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// NavigationPreferences retains ordered route paths independently of the current
// module registry, so temporarily unavailable pages keep their pinned position.
// The shared pinned-pages key lets users keep the same shortcuts across tenants.
type NavigationPreferences struct {
	FormatVersion int      `json:"formatVersion"`
	Pins          []string `json:"pins"`
}

func validateNavigation(key string, data json.RawMessage) error {
	switch key {
	case "layout":
		return validateNavigationLayout(data)
	case "pinned-pages":
		return validatePinnedPages(data)
	default:
		return fmt.Errorf("unsupported navigation preference key %q", key)
	}
}

func validatePinnedPages(data json.RawMessage) error {
	var preferences NavigationPreferences
	if err := decodeNavigationPreference(data, &preferences, "pins"); err != nil {
		return err
	}
	if preferences.FormatVersion != formatVersion {
		return fmt.Errorf("unsupported navigation preference format version %d", preferences.FormatVersion)
	}
	if preferences.Pins == nil || len(preferences.Pins) > 128 {
		return errors.New("pins must be an array of at most 128 paths")
	}
	seen := make(map[string]bool, len(preferences.Pins))
	for _, path := range preferences.Pins {
		if len(path) > 256 || !utf8.ValidString(path) || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, `\#`) {
			return errors.New("pins must contain local route paths without fragments")
		}
		for _, r := range path {
			if unicode.IsControl(r) || unicode.IsSpace(r) || r == '\uFEFF' {
				return errors.New("pin paths must not contain whitespace or control characters")
			}
		}
		if seen[path] {
			return errors.New("pin paths must be unique")
		}
		seen[path] = true
	}
	return nil
}

// NavigationForContext supplies the initial sidebar snapshot with the page so
// new users need no failing GET request for a preference they have not saved.
// Nil lets renderers disable pin controls when no preference store is configured.
func NavigationForContext(ctx context.Context) (*Document, error) {
	preferenceStore, ok := ctx.Value(storeContextKey{}).(*Store)
	if !ok || preferenceStore == nil {
		return nil, nil
	}
	userID := userIDFromContext(ctx)
	document, found, err := preferenceStore.Load(ctx, userID, "navigation", "pinned-pages")
	if err != nil {
		return nil, err
	}
	if !found {
		document.Value = json.RawMessage(`{"formatVersion":1,"pins":[]}`)
	}
	return &document, nil
}

// NavigationLayoutPreferences separates account-wide menu placement from pins
// and browser-specific dimensions, so saving one does not reset the others.
type NavigationLayoutPreferences struct {
	FormatVersion int    `json:"formatVersion"`
	Position      string `json:"position"`
}

func validateNavigationLayout(data json.RawMessage) error {
	var preferences NavigationLayoutPreferences
	if err := decodeNavigationPreference(data, &preferences, "position"); err != nil {
		return err
	}
	if preferences.FormatVersion != formatVersion {
		return fmt.Errorf("unsupported navigation layout format version %d", preferences.FormatVersion)
	}
	if preferences.Position != "top" && preferences.Position != "side" {
		return errors.New("navigation position must be top or side")
	}
	return nil
}

// NavigationLayoutForContext includes the saved position in the page response,
// avoiding a separate preference request during navigation initialization.
// Users without a saved choice, including renderers without storage, use side.
func NavigationLayoutForContext(ctx context.Context) (Document, error) {
	preferenceStore, ok := ctx.Value(storeContextKey{}).(*Store)
	if ok && preferenceStore != nil {
		document, found, err := preferenceStore.Load(ctx, userIDFromContext(ctx), "navigation", "layout")
		if err != nil {
			return Document{}, err
		}
		if found {
			return document, nil
		}
	}
	return Document{Value: json.RawMessage(`{"formatVersion":1,"position":"side"}`)}, nil
}

// JSONB keeps the last duplicate while Go's decoder can keep an earlier value,
// and Go accepts field-name casing that JavaScript rejects. Validate the wire
// keys before decoding so an accepted document has the same meaning everywhere.
func decodeNavigationPreference(data json.RawMessage, destination any, valueKey string) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	opening, err := decoder.Token()
	if err != nil {
		return err
	}
	if opening != json.Delim('{') {
		return errors.New("expected a navigation preference object")
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok || (key != "formatVersion" && key != valueKey) {
			return fmt.Errorf("unknown navigation preference field %q", key)
		}
		if seen[key] {
			return fmt.Errorf("duplicate navigation preference field %q", key)
		}
		seen[key] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
	}
	if _, err := decoder.Token(); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("expected one preference document")
	}
	return json.Unmarshal(data, destination)
}

// Reset writes a new version instead of restoring revision zero, so a stale tab
// cannot overwrite preferences saved after another tab cleared its navigation.
func (s *Store) resetNavigation(ctx context.Context, userID, key string) error {
	var value string
	switch key {
	case "pinned-pages":
		value = `{"formatVersion":1,"pins":[]}`
	case "layout":
		value = `{"formatVersion":1,"position":"side"}`
	default:
		return fmt.Errorf("unsupported navigation preference key %q", key)
	}
	result, err := s.pool.Exec(ctx, `
  INSERT INTO user_preferences (user_id, kind, key, preferences, revision)
  VALUES (@user_id, 'navigation', @key, @preferences::jsonb, 1)
  ON CONFLICT (user_id, kind, key) DO UPDATE
  SET preferences = EXCLUDED.preferences, revision = user_preferences.revision + 1, updated_at = now()
  WHERE user_preferences.revision < @max_revision
 `, pgx.NamedArgs{"user_id": userID, "key": key, "preferences": value, "max_revision": MaxRevision})
	if err != nil {
		return fmt.Errorf("reset navigation preferences: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrStaleRevision
	}
	return nil
}
