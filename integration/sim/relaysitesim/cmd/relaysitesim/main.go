// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Command relaysitesim runs a minimal remote-site backend inside an isolated
// Docker network for relay Agent call-home integration tests: NICo REST
// (:8080), mTLS NICo Forge gRPC (:1079), and certificate-authenticated SSH
// (:22).
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

type forgeServer struct {
	nicopb.UnimplementedForgeServer
}

func (s *forgeServer) Echo(_ context.Context, req *nicopb.EchoRequest) (*nicopb.EchoResponse, error) {
	return &nicopb.EchoResponse{Message: req.GetMessage()}, nil
}

func main() {
	expectedToken := flag.String("expected-token", "topology-oauth-token", "Required OAuth Bearer token for REST")
	expectedOrg := flag.String("expected-org", "test-org", "NICo organization path segment")
	sshUsername := flag.String("ssh-username", "maestro", "Authorized SSH principal")
	flag.Parse()

	restMux := http.NewServeMux()
	restMux.HandleFunc("GET /v2/org/{org}/nico/machine/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+*expectedToken {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		if r.PathValue("org") != *expectedOrg {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     r.PathValue("id"),
			"status": "Ready",
		})
	})
	restLn := mustListen(":8080")
	restServer := &http.Server{Handler: restMux, ReadHeaderTimeout: 10 * time.Second}

	grpcLn := mustListen(":1079")
	grpcServer := grpc.NewServer(grpc.Creds(credentials.NewTLS(mustGRPCServerTLS())))
	nicopb.RegisterForgeServer(grpcServer, &forgeServer{})

	sshLn := mustListen(":22")
	sshCfg := mustSSHServerConfig(*sshUsername)

	errCh := make(chan error, 3)
	go func() { errCh <- restServer.Serve(restLn) }()
	go func() { errCh <- grpcServer.Serve(grpcLn) }()
	go func() { errCh <- serveSSH(sshLn, sshCfg) }()

	log.Print("relaysitesim ready")
	log.Fatal(<-errCh)
}

func mustListen(addr string) net.Listener {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen %s: %v", addr, err)
	}
	return ln
}

func mustGRPCServerTLS() *tls.Config {
	cert, err := tls.LoadX509KeyPair("/certs/nico-server.crt", "/certs/nico-server.key")
	if err != nil {
		log.Fatalf("load gRPC server keypair: %v", err)
	}
	caPEM, err := os.ReadFile("/certs/nico-ca.crt")
	if err != nil {
		log.Fatalf("read gRPC client CA: %v", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		log.Fatal("parse gRPC client CA")
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
	}
}

func mustSSHServerConfig(allowedUser string) *ssh.ServerConfig {
	caBytes, err := os.ReadFile("/certs/ssh-user-ca.pub")
	if err != nil {
		log.Fatalf("read SSH user CA: %v", err)
	}
	userCA, _, _, _, err := ssh.ParseAuthorizedKey(caBytes)
	if err != nil {
		log.Fatalf("parse SSH user CA: %v", err)
	}
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatalf("generate SSH host key: %v", err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		log.Fatalf("build SSH host signer: %v", err)
	}
	checker := &ssh.CertChecker{
		IsUserAuthority: func(auth ssh.PublicKey) bool {
			return string(auth.Marshal()) == string(userCA.Marshal())
		},
	}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if meta.User() != allowedUser {
				return nil, fmt.Errorf("unexpected user %q", meta.User())
			}
			return checker.Authenticate(meta, key)
		},
	}
	cfg.AddHostKey(hostSigner)
	return cfg
}

func serveSSH(ln net.Listener, cfg *ssh.ServerConfig) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go handleSSHConn(conn, cfg)
	}
}

func handleSSHConn(rawConn net.Conn, cfg *ssh.ServerConfig) {
	defer rawConn.Close()
	sshConn, chans, reqs, err := ssh.NewServerConn(rawConn, cfg)
	if err != nil {
		return
	}
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)

	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "only session channels are supported")
			continue
		}
		ch, requests, accErr := newChan.Accept()
		if accErr != nil {
			return
		}
		go handleSSHSession(ch, requests)
	}
}

func handleSSHSession(ch ssh.Channel, requests <-chan *ssh.Request) {
	defer ch.Close()
	for req := range requests {
		if req.Type != "exec" {
			_ = req.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
			_ = req.Reply(false, nil)
			return
		}
		_ = req.Reply(true, nil)

		// Run via /bin/bash -c so sshexec's detached launch and polling scripts
		// execute identically to a screening node.
		cmd := exec.Command("/bin/bash", "-c", payload.Command)
		cmd.Stdin = ch
		cmd.Stdout = ch
		cmd.Stderr = ch.Stderr()
		var exitCode uint32
		if err := cmd.Run(); err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exitCode = uint32(exitErr.ExitCode())
			} else {
				exitCode = 1
			}
		}
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{exitCode}))
		return
	}
}
