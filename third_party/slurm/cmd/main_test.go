// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func testHostKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestWriteKnownHosts(t *testing.T) {
	original := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(testHostKey(t))))
	replacement := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(testHostKey(t))))
	for _, tt := range []struct {
		name  string
		port  int
		hosts string
	}{
		{name: "standard SSH port", port: 22, hosts: "localhost,127.0.0.1"},
		{name: "default fixture port", port: 2223, hosts: "[localhost]:2223,[127.0.0.1]:2223"},
		{name: "assigned high port", port: 49152, hosts: "[localhost]:49152,[127.0.0.1]:49152"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "fixture", "known_hosts")
			if err := writeKnownHosts(filename, original+" controller\n", tt.port); err != nil {
				t.Fatal(err)
			}
			if err := writeKnownHosts(filename, replacement+"\n", tt.port); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			want := tt.hosts + " " + replacement + "\n"
			if string(got) != want {
				t.Fatalf("known hosts = %q, want %q", got, want)
			}
			info, err := os.Stat(filename)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("permissions = %o, want 600", info.Mode().Perm())
			}
		})
	}
}

func TestWriteKnownHostsRejectsInvalidKey(t *testing.T) {
	valid := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(testHostKey(t))))
	for _, tt := range []struct {
		name string
		key  string
	}{
		{name: "empty"},
		{name: "missing key material", key: "ssh-ed25519"},
		{name: "malformed key material", key: "ssh-rsa example-public-key"},
		{name: "malformed second key", key: valid + "\nmalformed"},
		{name: "authorization options", key: "command=whoami " + valid},
	} {
		t.Run(tt.name, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "known_hosts")
			if err := writeKnownHosts(filename, tt.key, 2223); err == nil {
				t.Fatal("expected invalid public key error")
			}
			if _, err := os.Stat(filename); !os.IsNotExist(err) {
				t.Fatalf("invalid key must not write a file: %v", err)
			}
		})
	}
}

func TestWriteKnownHostsVerifiesEveryNegotiatedAlgorithm(t *testing.T) {
	ecdsaPrivate, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecdsaPublic, err := ssh.NewPublicKey(&ecdsaPrivate.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	rsaPrivate, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaPublic, err := ssh.NewPublicKey(&rsaPrivate.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	keys := []ssh.PublicKey{testHostKey(t), ecdsaPublic, rsaPublic}
	var input strings.Builder
	for _, key := range keys {
		input.Write(ssh.MarshalAuthorizedKey(key))
	}
	filename := filepath.Join(t.TempDir(), "known_hosts")
	if err := writeKnownHosts(filename, input.String(), 2223); err != nil {
		t.Fatal(err)
	}
	verify, err := knownhosts.New(filename)
	if err != nil {
		t.Fatal(err)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2223}
	for _, key := range keys {
		for _, hostname := range []string{"localhost:2223", "127.0.0.1:2223"} {
			if err := verify(hostname, remote, key); err != nil {
				t.Errorf("verify %s for %s: %v", key.Type(), hostname, err)
			}
		}
	}
	if err := verify("localhost:2223", remote, testHostKey(t)); err == nil {
		t.Fatal("untrusted replacement host key must be rejected")
	}
}

func TestValidateOptions(t *testing.T) {
	for _, tt := range []struct {
		name                       string
		workers, sshPort, httpPort int
		wantErr                    bool
	}{
		{name: "minislurm", workers: 4, sshPort: 2223, httpPort: 8081},
		{name: "fixture.1", workers: 1},
		{name: "", workers: 1, wantErr: true},
		{name: ".*", workers: 1, wantErr: true},
		{name: "fixture", workers: 0, wantErr: true},
		{name: "fixture", workers: 1, sshPort: -1, wantErr: true},
		{name: "fixture", workers: 1, httpPort: 65536, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := validateOptions(tt.name, tt.workers, tt.sshPort, tt.httpPort)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateOptions = %v, want error %v", err, tt.wantErr)
			}
		})
	}
}
