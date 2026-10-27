// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// prettyExtensions renders an opaque extensions payload as indented JSON for
// display on the report page. The contents are producer-defined and never
// interpreted. An empty or JSON-null payload yields an empty string with no
// error. A payload that cannot be indented (which should not happen for a value
// read from the jsonb column) yields a small JSON document embedding the error
// and the raw bytes, so the report surfaces the problem instead of a blank
// section, and returns the error so the caller also logs it.
func prettyExtensions(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		errDoc, _ := json.MarshalIndent(map[string]string{
			"error":          "extensions could not be formatted as JSON",
			"raw_extensions": string(raw),
		}, "", "  ")
		return string(errDoc), fmt.Errorf("failed to format extensions JSON: %w", err)
	}
	return buf.String(), nil
}
