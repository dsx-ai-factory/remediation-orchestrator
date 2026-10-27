// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
)

func TestHandleScreenTestCompare(t *testing.T) {
	m := &Module{logger: slogt.New(t)}

	req := httptest.NewRequest(http.MethodGet, "/screen-test/metrics/compare", nil)
	rec := httptest.NewRecorder()

	m.handleScreenTestCompare(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="screen-test-compare-root"`) {
		t.Errorf("body missing React mount point; got:\n%s", body)
	}
	if !strings.Contains(body, "Config Comparison") {
		t.Errorf("body missing page title; got:\n%s", body)
	}
	if !strings.Contains(body, "Compare hardware/software configurations") {
		t.Errorf("body missing page description; got:\n%s", body)
	}
}
