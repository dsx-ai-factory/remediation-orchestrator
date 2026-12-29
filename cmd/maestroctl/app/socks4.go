// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/net/http/httpproxy"
)

const (
	socks4Version          = 4
	socks4CommandConnect   = 1
	socks4Granted          = 90
	socks4DefaultPort      = "1080"
	socks4DialTimeout      = 30 * time.Second
	socks4HandshakeTimeout = 30 * time.Second
)

type proxyTransport struct {
	proxy            func(*url.URL) (*url.URL, error)
	lookupIPv4       func(context.Context, string) ([]netip.Addr, error)
	handshakeTimeout time.Duration
	base             *http.Transport
	socks4           map[string]*http.Transport
}

func newProxyTransport(config *httpproxy.Config) *proxyTransport {
	proxy := config.ProxyFunc()
	base := http.DefaultTransport.(*http.Transport).Clone()
	base.Proxy = func(request *http.Request) (*url.URL, error) {
		return proxy(request.URL)
	}
	t := &proxyTransport{
		proxy: proxy,
		lookupIPv4: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
		},
		handshakeTimeout: socks4HandshakeTimeout,
		base:             base,
		socks4:           map[string]*http.Transport{},
	}
	for _, value := range []string{config.HTTPProxy, config.HTTPSProxy} {
		proxyURL, err := url.Parse(value)
		if err != nil || proxyURL.Scheme != "socks4" {
			continue
		}
		address, userID := socks4Endpoint(proxyURL)
		transport := base.Clone()
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, target string) (net.Conn, error) {
			return t.dialSOCKS4(ctx, address, userID, target)
		}
		t.socks4[userID+"@"+address] = transport
	}
	return t
}

func socks4Endpoint(proxyURL *url.URL) (address, userID string) {
	address = proxyURL.Host
	if proxyURL.Port() == "" {
		address = net.JoinHostPort(proxyURL.Hostname(), socks4DefaultPort)
	}
	return address, proxyURL.User.Username()
}

func (t *proxyTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	proxyURL, err := t.proxy(request.URL)
	if err != nil {
		return nil, err
	}
	if proxyURL == nil || proxyURL.Scheme != "socks4" {
		return t.base.RoundTrip(request)
	}
	address, userID := socks4Endpoint(proxyURL)
	transport, ok := t.socks4[userID+"@"+address]
	if !ok {
		return nil, fmt.Errorf("socks4 proxy %s is not configured", address)
	}
	return transport.RoundTrip(request)
}

func (t *proxyTransport) CloseIdleConnections() {
	t.base.CloseIdleConnections()
	for _, transport := range t.socks4 {
		transport.CloseIdleConnections()
	}
}

func (t *proxyTransport) dialSOCKS4(ctx context.Context, proxyAddress, userID, target string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("socks4 target port %q: %w", portText, err)
	}
	ips, err := t.resolveIPv4(ctx, host)
	if err != nil {
		return nil, err
	}

	dialer := net.Dialer{Timeout: socks4DialTimeout}
	var errs []error
	for _, ip := range ips {
		conn, dialErr := dialer.DialContext(ctx, "tcp", proxyAddress)
		if dialErr != nil {
			return nil, fmt.Errorf("socks4 proxy %s: %w", proxyAddress, dialErr)
		}
		connectErr := socks4Connect(ctx, conn, ip, uint16(port), userID, t.handshakeTimeout)
		if connectErr == nil {
			return conn, nil
		}
		conn.Close()
		errs = append(errs, fmt.Errorf("socks4 connect %s (%s) via %s: %w", target, ip, proxyAddress, connectErr))
	}
	return nil, errors.Join(errs...)
}

func (t *proxyTransport) resolveIPv4(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		if !ip.Unmap().Is4() {
			return nil, fmt.Errorf("socks4 supports only IPv4 targets, got %s", host)
		}
		return []netip.Addr{ip.Unmap()}, nil
	}
	ips, err := t.lookupIPv4(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve %s for socks4: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("resolve %s for socks4: no IPv4 address", host)
	}
	for i, ip := range ips {
		ips[i] = ip.Unmap()
	}
	return ips, nil
}

func socks4Connect(ctx context.Context, conn net.Conn, ip netip.Addr, port uint16, userID string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}

	request := make([]byte, 0, 9+len(userID))
	request = append(request, socks4Version, socks4CommandConnect)
	request = binary.BigEndian.AppendUint16(request, port)
	ipv4 := ip.As4()
	request = append(request, ipv4[:]...)
	request = append(request, userID...)
	request = append(request, 0)
	if _, err := conn.Write(request); err != nil {
		return err
	}

	var reply [8]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return err
	}
	if reply[0] != 0 {
		return fmt.Errorf("unexpected reply version %d", reply[0])
	}
	if reply[1] != socks4Granted {
		return fmt.Errorf("request rejected with code %d", reply[1])
	}
	return nil
}
