// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agentrelay

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

type fakeResolver map[string][]netip.Addr

func (f fakeResolver) LookupNetIP(_ context.Context, _ string, host string) ([]netip.Addr, error) {
	addrs, ok := f[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	return addrs, nil
}

func TestParseTunnelPolicyRejectsBadInput(t *testing.T) {
	tests := []struct {
		name  string
		cidrs string
		ports string
	}{
		{name: "no CIDRs", cidrs: "", ports: "22"},
		{name: "malformed CIDR", cidrs: "10.0.0.0/33", ports: "22"},
		{name: "no ports", cidrs: "10.0.0.0/8", ports: ""},
		{name: "port zero", cidrs: "10.0.0.0/8", ports: "0"},
		{name: "named port", cidrs: "10.0.0.0/8", ports: "ssh"},
		{name: "port out of range", cidrs: "10.0.0.0/8", ports: "65536"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParseTunnelPolicy(tt.cidrs, tt.ports); err == nil {
				t.Fatalf("ParseTunnelPolicy(%q, %q) succeeded, want error", tt.cidrs, tt.ports)
			}
		})
	}
}

func TestTunnelPolicyResolve(t *testing.T) {
	policy, err := ParseTunnelPolicy("10.0.0.0/8, fd00::/8", "22,2222")
	if err != nil {
		t.Fatalf("ParseTunnelPolicy() error = %v", err)
	}
	policy.resolver = fakeResolver{
		"node-a.example.com":  {netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("10.1.2.3")},
		"outside.example.com": {netip.MustParseAddr("192.0.2.10")},
	}

	tests := []struct {
		name    string
		target  string
		want    netip.AddrPort
		wantErr error
	}{
		{name: "allowed IPv4 literal", target: "10.4.5.6:22", want: netip.MustParseAddrPort("10.4.5.6:22")},
		{name: "allowed IPv6 literal", target: "[fd00::1]:2222", want: netip.MustParseAddrPort("[fd00::1]:2222")},
		{name: "hostname picks first allowed address", target: "node-a.example.com:22", want: netip.MustParseAddrPort("10.1.2.3:22")},
		{name: "IPv4-mapped IPv6 is unmapped", target: "[::ffff:10.0.0.1]:22", want: netip.MustParseAddrPort("10.0.0.1:22")},
		{name: "port not allowed", target: "10.4.5.6:80", wantErr: ErrTunnelTargetDenied},
		{name: "address outside CIDRs", target: "192.0.2.10:22", wantErr: ErrTunnelTargetDenied},
		{name: "hostname outside CIDRs", target: "outside.example.com:22", wantErr: ErrTunnelTargetDenied},
		{name: "missing port", target: "10.4.5.6", wantErr: ErrTunnelTargetInvalid},
		{name: "non-numeric port", target: "10.4.5.6:ssh", wantErr: ErrTunnelTargetInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := policy.Resolve(context.Background(), tt.target)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Resolve(%q) error = %v, want %v", tt.target, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Resolve(%q) error = %v", tt.target, err)
			}
			if got != tt.want {
				t.Fatalf("Resolve(%q) = %v, want %v", tt.target, got, tt.want)
			}
		})
	}
}

// TestTunnelPolicyResolveDeniesZonedIPv6Literal covers a target using a
// link-local zoned address. netip.Prefix.Contains cannot represent a zone, so
// it reports no containment for any zoned address, denying it even though the
// policy allows the matching unzoned prefix.
func TestTunnelPolicyResolveDeniesZonedIPv6Literal(t *testing.T) {
	policy, err := ParseTunnelPolicy("fe80::/10", "22")
	if err != nil {
		t.Fatalf("ParseTunnelPolicy() error = %v", err)
	}

	_, err = policy.Resolve(context.Background(), "[fe80::1%eth0]:22")
	if !errors.Is(err, ErrTunnelTargetDenied) {
		t.Fatalf("Resolve(zoned IPv6 literal) error = %v, want %v", err, ErrTunnelTargetDenied)
	}
}

func TestTunnelPolicyResolveLookupFailure(t *testing.T) {
	policy, err := ParseTunnelPolicy("10.0.0.0/8", "22")
	if err != nil {
		t.Fatalf("ParseTunnelPolicy() error = %v", err)
	}
	policy.resolver = fakeResolver{}

	_, err = policy.Resolve(context.Background(), "missing.example.com:22")
	if err == nil || errors.Is(err, ErrTunnelTargetDenied) || errors.Is(err, ErrTunnelTargetInvalid) {
		t.Fatalf("Resolve() error = %v, want a lookup error that is neither denied nor invalid", err)
	}
}
