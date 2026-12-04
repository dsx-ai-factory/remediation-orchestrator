// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package userpreference

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"unicode"
	"unicode/utf8"
)

const (
	formatVersion    = 1
	maxColumns       = 256
	maxColumnIDBytes = 512
	minColumnWidth   = 60
	maxColumnWidth   = 4000
)

// ColumnPreference uses optional overrides so omitted fields retain the table's
// defaults, including defaults changed after a preference was saved.
type ColumnPreference struct {
	Visible *bool `json:"visible,omitempty"`
	WidthPx *int  `json:"widthPx,omitempty"`
}

// TablePreferences stores overrides by stable column ID so table rendering can apply
// them before sending HTML, even when the available columns change.
type TablePreferences struct {
	Revision      int64                       `json:"-"`
	FormatVersion int                         `json:"formatVersion"`
	Columns       map[string]ColumnPreference `json:"columns"`
}

// EmptyTable supplies a valid document for users without overrides, allowing their
// tables to follow the declared defaults.
func EmptyTable() TablePreferences {
	return TablePreferences{FormatVersion: formatVersion, Columns: make(map[string]ColumnPreference)}
}

// Validate rejects unsupported documents and bounds user-controlled values
// before they are persisted or used to render a table.
func (p TablePreferences) Validate() error {
	if p.FormatVersion != formatVersion {
		return fmt.Errorf("unsupported table preference format version %d", p.FormatVersion)
	}
	if p.Columns == nil {
		return errors.New("columns must be an object")
	}
	if len(p.Columns) > maxColumns {
		return fmt.Errorf("too many column preferences: %d", len(p.Columns))
	}
	for id, override := range p.Columns {
		if err := validateColumnID(id); err != nil {
			return fmt.Errorf("invalid column ID %q: %w", id, err)
		}
		if override.Visible == nil && override.WidthPx == nil {
			return fmt.Errorf("column %q has no overrides", id)
		}
		if override.WidthPx != nil && (*override.WidthPx < minColumnWidth || *override.WidthPx > maxColumnWidth) {
			return fmt.Errorf("column %q width must be between %d and %d pixels", id, minColumnWidth, maxColumnWidth)
		}
	}
	return nil
}

func validateColumnID(id string) error {
	if id == "" || len(id) > maxColumnIDBytes || !utf8.ValidString(id) {
		return fmt.Errorf("must be nonempty valid UTF-8 and at most %d bytes", maxColumnIDBytes)
	}
	for _, r := range id {
		if unicode.IsControl(r) {
			return errors.New("must not contain control characters")
		}
	}
	return nil
}

func validateTable(_ string, data json.RawMessage) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var preferences TablePreferences
	if err := decoder.Decode(&preferences); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("expected one preference document")
	}
	return preferences.Validate()
}

// LoadTableForRequest uses the same identity as API writes so initial HTML
// already reflects the user's overrides. Missing records retain table defaults.
func LoadTableForRequest(r *http.Request, key string) (TablePreferences, bool, error) {
	preferenceStore, ok := r.Context().Value(storeContextKey{}).(*Store)
	if !ok || preferenceStore == nil {
		return TablePreferences{}, false, errors.New("user preference store missing from request context")
	}
	document, found, err := preferenceStore.Load(r.Context(), UserIDFromRequest(r), "table", key)
	if err != nil {
		return TablePreferences{}, false, err
	}
	if !found {
		return EmptyTable(), false, nil
	}
	var preferences TablePreferences
	if err := json.Unmarshal(document.Value, &preferences); err != nil {
		return TablePreferences{}, false, fmt.Errorf("decode table preferences: %w", err)
	}
	preferences.Revision = document.Revision
	return preferences, true, nil
}
