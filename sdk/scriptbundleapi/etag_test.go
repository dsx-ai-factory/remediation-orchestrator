// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptbundleapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGenerationETag(t *testing.T) {
	recorder := httptest.NewRecorder()
	SetGenerationETag(recorder, 42)
	if got, want := recorder.Header().Get("ETag"), `"script-bundle-generation-42"`; got != want {
		t.Fatalf("ETag = %q, want %q", got, want)
	}
	request := httptest.NewRequest(http.MethodPut, "/bundle", nil)
	request.Header.Set("If-Match", GenerationETag(42))
	if got, apiErr := IfMatchGeneration(request); apiErr != nil || got != 42 {
		t.Fatalf("IfMatchGeneration() = %d, %v; want 42", got, apiErr)
	}
}
