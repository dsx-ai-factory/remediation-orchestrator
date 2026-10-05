// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"golang.org/x/crypto/ssh"
)

func TestRunSSHCommandGzip(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		server, channels, requests, serverErr := ssh.NewServerConn(conn, config)
		if serverErr != nil {
			t.Error(serverErr)
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			channel, requests, channelErr := incoming.Accept()
			if channelErr != nil {
				return
			}
			for request := range requests {
				if request.Type != "exec" {
					request.Reply(false, nil)
					continue
				}
				var payload struct{ Command string }
				if decodeErr := ssh.Unmarshal(request.Payload, &payload); decodeErr != nil {
					t.Error(decodeErr)
					channel.Close()
					return
				}
				request.Reply(true, nil)
				cmd := exec.Command("bash", "-c", payload.Command)
				cmd.Stdout = channel
				cmd.Stderr = channel.Stderr()
				var status uint32
				if runErr := cmd.Run(); runErr != nil {
					status = 1
				}
				channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
				channel.Close()
				break
			}
		}
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User: "test", HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()), Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })

	t.Run("large output", func(t *testing.T) {
		output, err := runSSHCommand(slogt.New(t), client, "head -c 3000000 /dev/zero")
		if err != nil {
			t.Fatal(err)
		}
		if len(output) != 3000000 || strings.Trim(string(output), "\x00") != "" {
			t.Fatal("large output changed during compression and decompression")
		}
	})
	t.Run("quoted command", func(t *testing.T) {
		output, err := runSSHCommand(slogt.New(t), client, `printf '%s' 'node data'`)
		if err != nil || string(output) != "node data" {
			t.Fatalf("output = %q, error = %v", output, err)
		}
	})
	t.Run("command failure survives gzip", func(t *testing.T) {
		output, err := runSSHCommand(slogt.New(t), client, `bash -c 'echo failed >&2; exit 7'`)
		if err == nil || output != nil || !strings.Contains(err.Error(), "failed") {
			t.Fatalf("output = %q, error = %v", output, err)
		}
		if !strings.Contains(err.Error(), "bash -o pipefail -c") || !strings.Contains(err.Error(), "| gzip -c") {
			t.Fatalf("error omits the full SSH command: %v", err)
		}
	})
}
