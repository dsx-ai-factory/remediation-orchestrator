// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	sshmod "github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func newSlurmSSHClient(t *testing.T) *ssh.Client {
	t.Helper()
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
	return client
}

func TestRunSSHCommandGzip(t *testing.T) {
	client := newSlurmSSHClient(t)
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

func TestInspectNodeWorkloadSSH(t *testing.T) {
	run := streamWorkloadCommand(newSlurmSSHClient(t))
	var n int64
	read := func(r io.Reader) error {
		var err error
		n, err = io.Copy(io.Discard, r)
		return err
	}
	if err := run(t.Context(), "head -c 3000000 /dev/zero", read); err != nil || n != 3000000 {
		t.Fatalf("streamed %d bytes: %v", n, err)
	}
	if err := run(t.Context(), "printf 'ok'; exit 7", read); err == nil || n != 2 {
		t.Fatalf("ignored remote failure after %d bytes: %v", n, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := run(ctx, "printf 'data'", func(r io.Reader) error {
		cancel()
		return read(r)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

type idleComputeHost struct{}

func (idleComputeHost) HandleCommand(_, command string) *simcore.CommandResult {
	if strings.Contains(command, "systemctl") {
		return &simcore.CommandResult{Stdout: activeStepUnit}
	}
	return &simcore.CommandResult{Stdout: emptyScopeOutput}
}

func TestInspectNodeWorkloadPinnedTransport(t *testing.T) {
	bridge := simcore.NewSSHBridge(simcore.SSHBridgeConfig{
		Handler: idleComputeHost{}, User: "test", Password: "test", Logger: slogt.New(t),
	})
	addr, err := bridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.Stop)

	for _, tc := range []struct {
		name                    string
		teleport, schedulerBusy bool
		wantLocal, wantStatus   string
	}{
		{"native with global Teleport", false, false, "CLEAR", "CLEAR"},
		{"direct Teleport without ID", true, false, "UNKNOWN", "UNKNOWN"},
		{"independent allocation", true, true, "UNKNOWN", "BUSY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInspectionWithTransport(t, tc.teleport)
			f.registry.Nodes[1].Identifiers = nil
			if tc.schedulerBusy {
				f.scheduler = &SchedulerWorkload{Status: "BUSY"}
			}
			// Only native SSH can reach the idle host. Give the activity
			// the opposite global flag to expose any transport re-selection.
			flags := featureflags.NewMockFeatureFlags(map[string]bool{sshmod.FeatureFlagSSHUseTeleport: !tc.teleport})
			transport, err := sshmod.NewModule(&sshmod.ModuleConfig{
				User: "test", Password: "test", AllowInsecureHostKey: true, DialAddress: addr,
				Teleport: sshmod.TeleportConfig{IdentityPath: t.TempDir() + "/missing"},
			}, worker.NewMockWorker(), nil, flags, "test")
			if err != nil {
				t.Fatal(err)
			}
			f.env.RegisterActivityWithOptions((&Module{ssh: transport}).inspectLocalWorkload,
				activity.RegisterOptions{Name: "slurm/inspect_local_workload", DisableAlreadyRegisteredCheck: true})
			got := f.run(t)
			if got.Local.Status != tc.wantLocal || got.Status != tc.wantStatus || tc.teleport && got.Local.Reason != "local_probe_failed" {
				t.Fatalf("status = %s, scheduler = %+v, local = %+v", got.Status, got.Scheduler, got.Local)
			}
		})
	}
}

func TestInspectNodeWorkloadInventoryGzip(t *testing.T) {
	run := streamWorkloadCommand(newSlurmSSHClient(t))
	rows := make([]string, 1000)
	for i := range rows {
		rows[i] = fmt.Sprintf(`{"name":"other%d","hostname":"other%d"}`, i, i)
	}
	nodes := slurmList("nodes", append(rows, idleNode)...)
	t.Setenv("TEST_NODES", nodes)
	t.Setenv("TEST_JOBS", slurmList("jobs", jobRow(42, "RUNNING")))
	const prelude = `
squeue() { printf '%s' "$TEST_JOBS"; }
scontrol() { printf '%s' "$TEST_NODES"; return "$TEST_EXIT"; }
export -f squeue scontrol
`
	for _, exit := range []string{"0", "7"} {
		t.Run("scontrol exit "+exit, func(t *testing.T) {
			t.Setenv("TEST_EXIT", exit)
			var wire strings.Builder
			results, collectErr := collectScheduler(t.Context(), func(ctx context.Context, cmd string, read func(io.Reader) error) error {
				if !strings.Contains(cmd, "show node") {
					return run(ctx, prelude+cmd, read)
				}
				return run(ctx, prelude+cmd, func(r io.Reader) error {
					if err := read(io.TeeReader(r, &wire)); err != nil {
						t.Fatalf("expected a complete inventory before command exit: %v", err)
					}
					return nil
				})
			}, []string{workloadTarget}, defaultWorkloadLimits)
			t.Logf("node inventory: %d bytes, %d bytes over SSH", len(nodes), wire.Len())
			if wire.Len() == 0 || wire.Len() >= len(nodes) {
				t.Error("expected compressed node inventory")
			}
			if exit == "0" {
				got := results[workloadTarget]
				if collectErr != nil || got == nil || got.Status != "BUSY" || len(got.Jobs) != 1 || got.Jobs[0].JobID != 42 {
					t.Fatalf("lost active job: %+v, %v", got, collectErr)
				}
			} else if collectErr == nil || results != nil {
				t.Fatalf("accepted failed scontrol output: %+v", results)
			}
		})
	}
}
