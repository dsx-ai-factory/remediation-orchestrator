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
	"os"
	"path/filepath"
	"testing"
)

func TestWriteKnownHosts(t *testing.T) {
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
			if err := writeKnownHosts(filename, "ssh-ed25519 example-public-key controller\n", tt.port); err != nil {
				t.Fatal(err)
			}
			if err := writeKnownHosts(filename, "ssh-ed25519 replacement-public-key\n", tt.port); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			want := tt.hosts + " ssh-ed25519 replacement-public-key\n"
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
	for _, key := range []string{"", "ssh-ed25519", "ssh-rsa example-public-key"} {
		t.Run(key, func(t *testing.T) {
			filename := filepath.Join(t.TempDir(), "known_hosts")
			if err := writeKnownHosts(filename, key, 2223); err == nil {
				t.Fatal("expected invalid public key error")
			}
			if _, err := os.Stat(filename); !os.IsNotExist(err) {
				t.Fatalf("invalid key must not write a file: %v", err)
			}
		})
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
