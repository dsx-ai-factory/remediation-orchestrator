// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
)

func TestSeededStartup(t *testing.T) {
	seed := filepath.Join(t.TempDir(), "seed.json")
	if err := os.WriteFile(seed, []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config{listenAddress: "127.0.0.1:0", seedFile: seed, controlTokenEnv: "TEST_GCP_CONTROL_TOKEN"}
	t.Setenv(cfg.controlTokenEnv, "")
	if _, err := newHandler(slogt.New(t), cfg); err == nil {
		t.Fatal("missing control token accepted")
	}
	t.Setenv(cfg.controlTokenEnv, strings.Repeat("s", 24))
	handler, err := newHandler(slogt.New(t), cfg)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/__fixture/state", nil)
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("s", 24))
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("state: %d %s", w.Code, w.Body)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = run(ctx, slogt.New(t), cfg); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(seed, []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = newHandler(slogt.New(t), cfg); err == nil {
		t.Fatal("invalid seed accepted")
	}
}
