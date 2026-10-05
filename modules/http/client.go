// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package http

import (
	"context"
	"crypto/tls"
	"net"
	stdhttp "net/http"
	"time"
)

// newHTTPClient builds an HTTP client honoring the module's connectivity options.
// forceIPv4 dials tcp4 only (VPN/IPv6 black-hole workaround); disableHTTP2 pins the
// transport to HTTP/1.1 (some upstreams leave HTTP/2 streams half-open).
func newHTTPClient(timeout time.Duration, forceIPv4, disableHTTP2 bool) *stdhttp.Client {
	transport := stdhttp.DefaultTransport.(*stdhttp.Transport).Clone()

	if forceIPv4 {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		transport.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp4", addr)
		}
	}
	if disableHTTP2 {
		transport.ForceAttemptHTTP2 = false
		transport.TLSNextProto = map[string]func(string, *tls.Conn) stdhttp.RoundTripper{}
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{}
		}
		transport.TLSClientConfig.NextProtos = []string{"http/1.1"}
	}

	return &stdhttp.Client{Transport: transport, Timeout: timeout}
}
