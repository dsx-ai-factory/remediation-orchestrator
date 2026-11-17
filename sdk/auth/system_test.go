// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"net/http"
	"testing"

	"github.com/neilotoole/slogt"
)

const testTrustedIssuers = `[{"issuer":"https://issuer.example.com","audience":"nro","jwksUrl":"https://issuer.example.com/keys"}]`

func TestConfigAuthenticates(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want bool
	}{
		{name: "dex", cfg: Config{DexIssuerURL: "https://dex.example.com", DisableNVProxy: true}, want: true},
		{name: "oidc", cfg: Config{EnableOIDC: true, DisableNVProxy: true}, want: true},
		{name: "teleport", cfg: Config{EnableTeleport: true, DisableNVProxy: true}, want: true},
		{name: "kubernetes", cfg: Config{EnableKubernetes: true, DisableNVProxy: true}, want: true},
		{name: "nvproxy", cfg: Config{DisableNVProxy: false}, want: true},
		{name: "nothing enabled", cfg: Config{DisableNVProxy: true}, want: false},
		{name: "dex backend without an issuer builds no provider", cfg: Config{DexBackendURL: "https://dex.example.com", DisableNVProxy: true}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.Authenticates(); got != tt.want {
				t.Fatalf("Authenticates() = %v, want %v", got, tt.want)
			}
		})
	}
}

// Authenticates is checked before Setup runs, so it must agree with the chain
// Setup builds. These rows are the switches that build offline.
func TestConfigAuthenticatesMatchesSetupChain(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "nothing enabled", cfg: Config{DisableNVProxy: true}},
		{name: "oidc", cfg: Config{EnableOIDC: true, DisableNVProxy: true, TrustedJWTIssuers: testTrustedIssuers}},
		{name: "nvproxy", cfg: Config{TrustedJWTIssuers: testTrustedIssuers}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sys, err := Setup(t.Context(), tt.cfg, nil, http.NewServeMux(), slogt.New(t))
			if err != nil {
				t.Fatalf("Setup() error = %v", err)
			}
			t.Cleanup(func() { sys.StopCleanup(nil) })
			if got, want := len(sys.chain) > 0, tt.cfg.Authenticates(); got != want {
				t.Fatalf("Setup built %d providers, Authenticates() = %v", len(sys.chain), want)
			}
		})
	}
}
