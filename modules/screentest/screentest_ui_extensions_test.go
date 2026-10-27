// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPrettyExtensions(t *testing.T) {
	tests := []struct {
		name         string
		raw          json.RawMessage
		want         string
		wantContains []string
		wantErr      bool
	}{
		{
			name: "nil payload",
			raw:  nil,
			want: "",
		},
		{
			name: "json null",
			raw:  json.RawMessage(`null`),
			want: "",
		},
		{
			name:         "invalid json surfaces error and raw payload",
			raw:          json.RawMessage(`{"unterminated`),
			wantContains: []string{`"error"`, "unterminated"},
			wantErr:      true,
		},
		{
			name: "object indented",
			raw:  json.RawMessage(`{"summary": {"passed": 1}, "host": "node-1"}`),
			want: "{\n  \"summary\": {\n    \"passed\": 1\n  },\n  \"host\": \"node-1\"\n}",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := prettyExtensions(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Errorf("prettyExtensions() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantContains != nil {
				for _, sub := range tt.wantContains {
					if !strings.Contains(got, sub) {
						t.Errorf("prettyExtensions() = %q, want substring %q", got, sub)
					}
				}
				return
			}
			if got != tt.want {
				t.Errorf("prettyExtensions() = %q, want %q", got, tt.want)
			}
		})
	}
}
