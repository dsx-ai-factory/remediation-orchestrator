// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	temporallog "go.temporal.io/sdk/log"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type stalledAgent struct {
	agent.Agent
	stallList bool
	entered   chan struct{}
	release   chan struct{}
	once      sync.Once
}

func (a *stalledAgent) stall() {
	a.once.Do(func() { close(a.entered) })
	<-a.release
}

func (a *stalledAgent) List() ([]*agent.Key, error) {
	if a.stallList {
		a.stall()
	}
	return a.Agent.List()
}

func (a *stalledAgent) Sign(key ssh.PublicKey, data []byte) (*ssh.Signature, error) {
	a.stall()
	return a.Agent.Sign(key, data)
}

func TestSSHAgentOperationsRespectConnectionContext(t *testing.T) {
	for _, operation := range []string{"list", "sign"} {
		for _, interruption := range []string{"cancel", "deadline"} {
			t.Run(operation+"/"+interruption, func(t *testing.T) {
				// Unix socket paths must fit even when Bazel's test directory is deeply nested.
				dir, tempErr := os.MkdirTemp("/tmp", "ssh-agent-test-")
				if tempErr != nil {
					t.Fatal(tempErr)
				}
				t.Cleanup(func() { os.RemoveAll(dir) })
				socket := filepath.Join(dir, "agent.sock")
				listener, listenErr := net.Listen("unix", socket)
				if listenErr != nil {
					t.Fatal(listenErr)
				}
				t.Cleanup(func() { listener.Close() })
				t.Setenv("SSH_AUTH_SOCK", socket)
				_, private, keyErr := ed25519.GenerateKey(rand.Reader)
				if keyErr != nil {
					t.Fatal(keyErr)
				}
				keyring := agent.NewKeyring()
				if err := keyring.Add(agent.AddedKey{PrivateKey: private}); err != nil {
					t.Fatal(err)
				}
				a := &stalledAgent{Agent: keyring, stallList: operation == "list", entered: make(chan struct{}), release: make(chan struct{})}
				var releaseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(a.release) }) }
				t.Cleanup(release)
				agentDone := make(chan struct{})
				go func() {
					defer close(agentDone)
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					defer conn.Close()
					agent.ServeAgent(a, conn)
				}()

				server, serverErr := net.Listen("tcp", "127.0.0.1:0")
				if serverErr != nil {
					t.Fatal(serverErr)
				}
				t.Cleanup(func() { server.Close() })
				hostSigner, signerErr := ssh.NewSignerFromKey(private)
				if signerErr != nil {
					t.Fatal(signerErr)
				}
				serverConfig := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
				serverConfig.AddHostKey(hostSigner)
				serverDone := make(chan struct{})
				go func() {
					defer close(serverDone)
					conn, err := server.Accept()
					if err != nil {
						return
					}
					defer conn.Close()
					sshConn, _, _, err := ssh.NewServerConn(conn, serverConfig)
					if err == nil {
						sshConn.Close()
					}
				}()
				// The deadline variant expires through the configured connection budget;
				// cancellation interrupts the same budget while the agent is blocked.
				budget := 2 * time.Second
				ctx, cancel := context.WithTimeout(t.Context(), budget)
				defer cancel()
				knownHosts := ""
				sa := &sshActivities{config: ModuleConfig{
					UseSSHAgent: true, User: "agent-user", ConnectTimeout: budget,
					ClientOptions: map[string]*ClientOptions{clientOptionsNameDefault: {KnownHostsFile: &knownHosts}},
				}}
				result := make(chan error, 1)
				go func() {
					config, _, closeAuth, err := sa.getSSHClientConfigAndPort(ctx, temporallog.NewStructuredLogger(slogt.New(t)), clientOptionsNameDefault)
					if err == nil {
						defer closeAuth()
						client, dialErr := sa.dialDirectSSH(ctx, server.Addr().String(), config)
						err = dialErr
						if client != nil {
							client.Close()
						}
					}
					result <- err
				}()
				select {
				case <-a.entered:
				case err := <-result:
					t.Fatalf("connection returned before agent %s blocked: %v", operation, err)
				case <-t.Context().Done():
					t.Fatal(t.Context().Err())
				}
				expected := context.DeadlineExceeded
				if interruption == "cancel" {
					cancel()
					expected = context.Canceled
				}
				select {
				case err := <-result:
					if !errors.Is(err, expected) {
						t.Fatalf("blocked agent %s returned %v, want %v", operation, err, expected)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("agent operation outlived cancellation/deadline")
				}
				release()
				listener.Close()
				server.Close()
				<-agentDone
				<-serverDone
			})
		}
	}
}
