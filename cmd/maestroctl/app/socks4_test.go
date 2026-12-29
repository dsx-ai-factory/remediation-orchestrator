// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http/httpproxy"
)

type socks4Request struct {
	command byte
	ip      netip.Addr
	port    uint16
	userID  string
}

const (
	socks4NoReply  = 0
	socks4Rejected = 91
)

func startSOCKS4Proxy(t *testing.T, reply func(socks4Request) byte) (string, <-chan socks4Request) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	requests := make(chan socks4Request, 8)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveSOCKS4(t, conn, reply, requests)
		}
	}()
	return listener.Addr().String(), requests
}

func serveSOCKS4(t *testing.T, conn net.Conn, reply func(socks4Request) byte, requests chan<- socks4Request) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	var header [8]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		t.Errorf("read socks4 request: %v", err)
		return
	}
	userID, err := reader.ReadString(0)
	if err != nil {
		t.Errorf("read socks4 user ID: %v", err)
		return
	}
	if header[0] != socks4Version {
		t.Errorf("socks4 version = %d, want %d", header[0], socks4Version)
	}
	request := socks4Request{
		command: header[1],
		port:    binary.BigEndian.Uint16(header[2:4]),
		ip:      netip.AddrFrom4([4]byte(header[4:8])),
		userID:  strings.TrimSuffix(userID, "\x00"),
	}
	requests <- request
	code := reply(request)
	if code == socks4NoReply {
		_, _ = io.Copy(io.Discard, reader)
		return
	}
	if code != socks4Granted {
		_, _ = conn.Write([]byte{0, code, 0, 0, 0, 0, 0, 0})
		return
	}
	target, err := net.Dial("tcp", netip.AddrPortFrom(request.ip, request.port).String())
	if err != nil {
		t.Errorf("dial target: %v", err)
		return
	}
	defer target.Close()
	if _, err = conn.Write([]byte{0, socks4Granted, 0, 0, 0, 0, 0, 0}); err != nil {
		t.Errorf("write socks4 reply: %v", err)
		return
	}
	go func() {
		_, _ = io.Copy(target, reader)
		target.Close()
	}()
	_, _ = io.Copy(conn, target)
}

func replyWith(code byte) func(socks4Request) byte {
	return func(socks4Request) byte { return code }
}

func startOKServer(t *testing.T) int {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(server.Close)
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	port, err := strconv.Atoi(serverURL.Port())
	if err != nil {
		t.Fatalf("parse server port: %v", err)
	}
	return port
}

func getOK(t *testing.T, client *http.Client, target string) {
	t.Helper()
	response, err := client.Get(target)
	if err != nil {
		t.Fatalf("GET through socks4: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if string(body) != "ok" {
		t.Fatalf("body = %q, want ok", body)
	}
}

func newSOCKS4Client(proxyAddress string, ips ...netip.Addr) *http.Client {
	client := newAPIHTTPClientWithProxy(&httpproxy.Config{HTTPProxy: "socks4://maestroctl@" + proxyAddress})
	client.Transport.(*proxyTransport).lookupIPv4 = func(context.Context, string) ([]netip.Addr, error) {
		return ips, nil
	}
	return client
}

func TestAPIClientResolvesNamesLocallyForSOCKS4(t *testing.T) {
	port := startOKServer(t)
	proxyAddress, requests := startSOCKS4Proxy(t, replyWith(socks4Granted))

	getOK(t, newSOCKS4Client(proxyAddress, netip.MustParseAddr("127.0.0.1")), "http://maestro.example.com:"+strconv.Itoa(port))

	request := <-requests
	want := socks4Request{
		command: socks4CommandConnect,
		ip:      netip.MustParseAddr("127.0.0.1"),
		port:    uint16(port),
		userID:  "maestroctl",
	}
	if request != want {
		t.Fatalf("socks4 request = %+v, want %+v", request, want)
	}
}

func TestAPIClientTriesEachIPv4AddressThroughSOCKS4(t *testing.T) {
	port := startOKServer(t)
	unreachable := netip.MustParseAddr("192.0.2.1")
	reachable := netip.MustParseAddr("127.0.0.1")
	proxyAddress, requests := startSOCKS4Proxy(t, func(request socks4Request) byte {
		if request.ip == unreachable {
			return socks4Rejected
		}
		return socks4Granted
	})

	getOK(t, newSOCKS4Client(proxyAddress, unreachable, reachable), "http://maestro.example.com:"+strconv.Itoa(port))

	for _, want := range []netip.Addr{unreachable, reachable} {
		if request := <-requests; request.ip != want {
			t.Fatalf("socks4 request IP = %s, want %s", request.ip, want)
		}
	}
}

func TestAPIClientReportsSOCKS4Rejection(t *testing.T) {
	proxyAddress, requests := startSOCKS4Proxy(t, replyWith(socks4Rejected))

	_, err := newSOCKS4Client(proxyAddress, netip.MustParseAddr("192.0.2.1")).Get("http://maestro.example.com:9")
	if err == nil || !strings.Contains(err.Error(), "rejected with code 91") {
		t.Fatalf("GET error = %v, want socks4 rejection", err)
	}
	<-requests
}

func TestAPIClientTimesOutSOCKS4Handshake(t *testing.T) {
	proxyAddress, requests := startSOCKS4Proxy(t, replyWith(socks4NoReply))

	client := newSOCKS4Client(proxyAddress, netip.MustParseAddr("192.0.2.1"))
	client.Transport.(*proxyTransport).handshakeTimeout = 50 * time.Millisecond
	_, err := client.Get("http://maestro.example.com:9")
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("GET error = %v, want handshake deadline", err)
	}
	<-requests
}
