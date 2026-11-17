// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"testing"

	"github.com/neilotoole/slogt"
)

const authenticatesTestIssuers = `[{"issuer":"https://issuer.example.com","audience":"nro","jwksUrl":"https://issuer.example.com/keys"}]`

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
		{name: "nvproxy", cfg: Config{}, want: true},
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

// Authenticates is read before NewChain runs, so the two must agree. The rows
// are the switches that build without a live issuer.
func TestConfigAuthenticatesMatchesNewChain(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "nothing enabled", cfg: Config{DisableNVProxy: true}},
		{name: "oidc", cfg: Config{EnableOIDC: true, DisableNVProxy: true, TrustedJWTIssuers: authenticatesTestIssuers}},
		{name: "nvproxy", cfg: Config{TrustedJWTIssuers: authenticatesTestIssuers}},
		{name: "teleport", cfg: Config{EnableTeleport: true, DisableNVProxy: true, TeleportIssuer: "teleport.example.com", TeleportAudience: "https://nro.example.com", TeleportJWKSURL: "https://teleport.example.com/.well-known/jwks.json"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chain, err := NewChain(t.Context(), tt.cfg, slogt.New(t))
			if err != nil {
				t.Fatalf("NewChain() error = %v", err)
			}
			if got, want := len(chain) > 0, tt.cfg.Authenticates(); got != want {
				t.Fatalf("NewChain built %d providers, Authenticates() = %v", len(chain), want)
			}
		})
	}
}
