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
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

var (
	ErrTunnelTargetDenied  = errors.New("tunnel target not allowed")
	ErrTunnelTargetInvalid = errors.New("tunnel target invalid")
)

type hostResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// TunnelPolicy limits tunnel targets so a valid client certificate cannot turn
// the Agent into a general-purpose proxy.
type TunnelPolicy struct {
	prefixes []netip.Prefix
	ports    map[uint16]struct{}
	resolver hostResolver
}

// ParseTunnelPolicy parses comma-separated CIDRs and ports from Agent flags.
func ParseTunnelPolicy(cidrs, ports string) (*TunnelPolicy, error) {
	if strings.TrimSpace(cidrs) == "" {
		return nil, errors.New("tunnel policy requires at least one allowed CIDR")
	}
	policy := &TunnelPolicy{ports: make(map[uint16]struct{}), resolver: net.DefaultResolver}
	for _, raw := range strings.Split(cidrs, ",") {
		prefix, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("parse allowed CIDR %q: %w", raw, err)
		}
		policy.prefixes = append(policy.prefixes, prefix.Masked())
	}
	for _, raw := range strings.Split(ports, ",") {
		port, err := strconv.ParseUint(strings.TrimSpace(raw), 10, 16)
		if err != nil || port == 0 {
			return nil, fmt.Errorf("parse allowed port %q: must be 1-65535", raw)
		}
		policy.ports[uint16(port)] = struct{}{}
	}
	return policy, nil
}

// Resolve returns the address to dial for target. Callers must dial the
// returned address rather than the hostname so a DNS change between the check
// and the dial cannot bypass the allowlist.
func (p *TunnelPolicy) Resolve(ctx context.Context, target string) (netip.AddrPort, error) {
	host, portText, err := net.SplitHostPort(target)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: %q: %v", ErrTunnelTargetInvalid, target, err)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("%w: port %q: %v", ErrTunnelTargetInvalid, portText, err)
	}
	if _, ok := p.ports[uint16(port)]; !ok {
		return netip.AddrPort{}, fmt.Errorf("%w: port %d", ErrTunnelTargetDenied, port)
	}
	addrs, err := p.lookup(ctx, host)
	if err != nil {
		return netip.AddrPort{}, err
	}
	for _, addr := range addrs {
		addr = addr.Unmap()
		for _, prefix := range p.prefixes {
			if prefix.Contains(addr) {
				return netip.AddrPortFrom(addr, uint16(port)), nil
			}
		}
	}
	return netip.AddrPort{}, fmt.Errorf("%w: %s resolves outside allowed CIDRs", ErrTunnelTargetDenied, host)
}

func (p *TunnelPolicy) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr}, nil
	}
	addrs, err := p.resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("resolve tunnel target %q: %w", host, err)
	}
	return addrs, nil
}
