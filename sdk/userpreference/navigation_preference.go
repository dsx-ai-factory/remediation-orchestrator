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
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var preferences NavigationPreferences
	if err := decoder.Decode(&preferences); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("expected one preference document")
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
			if unicode.IsControl(r) || unicode.IsSpace(r) {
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
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var preferences NavigationLayoutPreferences
	if err := decoder.Decode(&preferences); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("expected one preference document")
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
