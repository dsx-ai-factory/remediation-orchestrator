// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package insights

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSetJSONDownloadHeader(t *testing.T) {
	tests := []struct {
		name   string
		target string
		want   string
	}{
		{
			name:   "ordinary request",
			target: "/api/v1/insights/host_determination",
		},
		{
			name:   "download disabled",
			target: "/api/v1/insights/host_determination?download=false",
		},
		{
			name:   "download enabled",
			target: "/api/v1/insights/host_determination?download=true",
			want:   `attachment; filename="host_determination.json"`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, test.target, nil)
			w := httptest.NewRecorder()

			setJSONDownloadHeader(w, req, "host_determination.json")

			if got := w.Header().Get("Content-Disposition"); got != test.want {
				t.Errorf("Content-Disposition = %q, want %q", got, test.want)
			}
		})
	}
}
