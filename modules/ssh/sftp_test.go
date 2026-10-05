// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ssh

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/sshdockersim"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// testMemFileSource is a thread-safe in-memory FileSource for SFTP tests.
// It avoids the intentional 1.1s sleep in scriptrt_testing_module's memoryFileSource,
// which only makes sense inside a Temporal activity context.
type testMemFileSource struct {
	mu    sync.RWMutex
	files map[string][]byte
}

func (fs *testMemFileSource) OpenFile(_ context.Context, _, internalID string) (io.ReadCloser, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	data, ok := fs.files[internalID]
	if !ok {
		return nil, fmt.Errorf("file %q not in test file source", internalID)
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

const sftpTestSourceName = "sftp-test-mem"

var (
	sftpTestFS                 = &testMemFileSource{files: make(map[string][]byte)}
	sftpTestFileSourceRegister sync.Once
)

func registerSFTPTestFileSource() {
	sftpTestFileSourceRegister.Do(func() {
		scriptrt.RegisterFileSource(sftpTestSourceName, sftpTestFS)
	})
}

// makeTestFile stores content in the in-memory source and returns a *scriptrt.File.
// internalID must be unique across concurrent test cases.
func makeTestFile(internalID string, content []byte) *scriptrt.File {
	sftpTestFS.mu.Lock()
	sftpTestFS.files[internalID] = content
	sftpTestFS.mu.Unlock()
	return scriptrt.NewFile(internalID, sftpTestSourceName, internalID)
}

// sftpSetup starts one Docker SSH container and returns an sshActivities
// configured with password auth and insecure host key.
func sftpSetup(t *testing.T) (*sshActivities, *sshdockersim.SSHDockerSimulator) {
	t.Helper()
	sim, err := sshdockersim.NewSSHDockerSimulator(
		sshdockersim.WithContainers("target"),
		sshdockersim.WithUsername("executive"),
		sshdockersim.WithGroupName("c-suite"),
	)
	if err != nil {
		t.Fatalf("failed to create simulator: %v", err)
	}
	if err := sim.Start(t); err != nil {
		t.Fatalf("failed to start simulator: %v", err)
	}
	sa := &sshActivities{
		metrics: NewMetrics("test"),
		config: ModuleConfig{
			User:           sim.Username,
			ConnectTimeout: 30 * time.Second,
			ClientOptions: map[string]*ClientOptions{
				clientOptionsNameDefault: {
					Password:       sim.Password,
					KnownHostsFile: knownHosts(""),
				},
			},
		},
	}
	return sa, sim
}

// sshRun executes a shell command on the container and returns trimmed stdout.
// The test fails immediately if the command errors.
func sshRun(t *testing.T, sim *sshdockersim.SSHDockerSimulator, command string) string {
	t.Helper()
	client, err := ssh.Dial("tcp", sim.GetContainerAddress("target"), &ssh.ClientConfig{
		User:            sim.Username,
		Auth:            []ssh.AuthMethod{ssh.Password(sim.Password)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	})
	if err != nil {
		t.Fatalf("ssh dial: %v", err)
	}
	defer client.Close()

	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer sess.Close()

	out, err := sess.Output(command)
	if err != nil {
		t.Fatalf("command %q: %v", command, err)
	}
	return strings.TrimSpace(string(out))
}

func TestWriteFile(t *testing.T) {
	registerSFTPTestFileSource()
	t.Parallel()

	sa, sim := sftpSetup(t)
	host := sim.GetContainerAddress("target")

	// Seed the overwrite target so the overwrite case has pre-existing content to clobber.
	sshRun(t, sim, "echo 'first write' > /tmp/sftp-overwrite.txt")

	tests := []struct {
		name         string
		remotePath   string
		content      []byte
		wantBytes    int64
		verifyCmd    string // shell command whose stdout must equal verifyExpect
		verifyExpect string
	}{
		{
			name:         "small file lands at correct path with right content",
			remotePath:   "/tmp/sftp-small.txt",
			content:      []byte("hello sftp world"),
			wantBytes:    16,
			verifyCmd:    "cat /tmp/sftp-small.txt",
			verifyExpect: "hello sftp world",
		},
		{
			name:         "write to non-existent parent directory creates dirs via MkdirAll",
			remotePath:   "/tmp/sftp-nested/dir/file.txt",
			content:      []byte("nested content"),
			wantBytes:    14,
			verifyCmd:    "cat /tmp/sftp-nested/dir/file.txt",
			verifyExpect: "nested content",
		},
		{
			name:         "BytesWritten matches actual byte count for larger content",
			remotePath:   "/tmp/sftp-larger.txt",
			content:      bytes.Repeat([]byte("ab"), 512),
			wantBytes:    1024,
			verifyCmd:    "wc -c < /tmp/sftp-larger.txt",
			verifyExpect: "1024",
		},
		{
			name:         "overwrite replaces previous file content",
			remotePath:   "/tmp/sftp-overwrite.txt",
			content:      []byte("second write"),
			wantBytes:    12,
			verifyCmd:    "cat /tmp/sftp-overwrite.txt",
			verifyExpect: "second write",
		},
	}

	// Register all file contents before launching parallel subtests.
	files := make([]*scriptrt.File, len(tests))
	for i, tc := range tests {
		files[i] = makeTestFile(fmt.Sprintf("sftp-test-%d", i), tc.content)
	}

	for i, tc := range tests {
		i, tc := i, tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var env testsuite.WorkflowTestSuite
			activityEnv := env.NewTestActivityEnvironment()
			activityEnv.RegisterActivity(sa.writeFileActivity)

			val, err := activityEnv.ExecuteActivity(sa.writeFileActivity, writeFileActivityArgs{
				Host:       host,
				RemotePath: tc.remotePath,
				File:       files[i],
			})
			if err != nil {
				t.Fatalf("writeFileActivity: %v", err)
			}

			var result writeFileActivityResult
			if err := val.Get(&result); err != nil {
				t.Fatalf("decode result: %v", err)
			}
			if result.BytesWritten != tc.wantBytes {
				t.Errorf("BytesWritten = %d, want %d", result.BytesWritten, tc.wantBytes)
			}

			if tc.verifyCmd != "" {
				got := sshRun(t, sim, tc.verifyCmd)
				if got != tc.verifyExpect {
					t.Errorf("verify %q: got %q, want %q", tc.verifyCmd, got, tc.verifyExpect)
				}
			}
		})
	}
}
