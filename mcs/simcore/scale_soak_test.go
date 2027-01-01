// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
)

// clusterHandler routes bridge commands into a real ClusterState, mirroring the
// wiring in cmd/mcs. Default/unknown sessions land on the first node so
// cluster-scoped commands (sinfo) still resolve.
type clusterHandler struct {
	cluster   *mcs.ClusterState
	firstNode string
}

func (h *clusterHandler) HandleCommand(nodeID, command string) *CommandResult {
	if nodeID == "" || nodeID == "default" || nodeID == "unknown" {
		nodeID = h.firstNode
	}
	resp, err := h.cluster.ResolveCommand(nodeID, command)
	if err != nil {
		return &CommandResult{Stderr: err.Error(), ExitCode: 1}
	}
	return &CommandResult{Stdout: resp.Stdout, Stderr: resp.Stderr, ExitCode: resp.ExitCode}
}

// TestSSHBridgeScale1800 is the stage-0 scale soak: an 1800-node cluster behind
// the bridge must boot instantly, answer per-node commands with low latency,
// and survive 300 concurrent SSH sessions without errors. Reported numbers
// (t.Log) inform load-test planning; assertions only guard correctness.
func TestSSHBridgeScale1800(t *testing.T) {
	const nodeCount = 1800
	const concurrency = 300

	nodeIDs := make([]string, nodeCount)
	cfg := mcs.ClusterConfig{
		ClusterID:   "mcs-loadtest",
		GPUModel:    "NVIDIA GB200",
		GPUsPerNode: 4,
		Nodes:       make([]mcs.NodeConfig, nodeCount),
	}
	for i := range nodeIDs {
		nodeIDs[i] = fmt.Sprintf("nvl-load-%05d", i+1)
		cfg.Nodes[i] = mcs.NodeConfig{ID: nodeIDs[i]}
	}

	bootStart := time.Now()
	cluster, err := mcs.NewClusterStateFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewClusterStateFromConfig: %v", err)
	}
	mcsrender.RegisterDefaults(cluster)
	bootElapsed := time.Since(bootStart)

	bridge := NewSSHBridge(SSHBridgeConfig{
		Handler:  &clusterHandler{cluster: cluster, firstNode: nodeIDs[0]},
		User:     "mcs",
		Password: "mcs",
	})
	addr, err := bridge.Start()
	if err != nil {
		t.Fatalf("bridge start: %v", err)
	}
	defer bridge.Stop()

	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	t.Logf("boot: %d nodes in %v, heap %.1f MB", nodeCount, bootElapsed, float64(m.HeapAlloc)/1e6)

	// Phase B: sequential per-command latency over one connection, using the
	// same two-phase protocol the Remediation Orchestrator ssh module drives.
	client := newTestSSHClient(t, addr, "mcs", "mcs")
	defer client.Close()
	const seqRuns = 100
	seqStart := time.Now()
	for i := 0; i < seqRuns; i++ {
		node := nodeIDs[(i*37)%nodeCount]
		dir := fmt.Sprintf("/tmp/soak-seq/%d", i)
		if _, _, code := runSSHBashScript(t, client, phase1Script(node, "nvidia-smi -L", dir)); code != 0 {
			t.Fatalf("sequential phase1 %d on %s: exit=%d", i, node, code)
		}
		stdout, _, _ := runSSHBashScript(t, client, phase2Script(dir))
		if !strings.Contains(stdout, "GPU") {
			t.Fatalf("sequential run %d on %s: stdout=%q", i, node, stdout)
		}
	}
	seqElapsed := time.Since(seqStart)
	t.Logf("sequential: %d commands (2 sessions each) in %v (%.1f ms/cmd)", seqRuns, seqElapsed, float64(seqElapsed.Milliseconds())/seqRuns)

	// Phase C: concurrent session storm -- one command per node, over
	// `concurrency` simultaneous SSH connections.
	var failures atomic.Int64
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	stormStart := time.Now()
	for _, node := range nodeIDs {
		wg.Add(1)
		sem <- struct{}{}
		go func(node string) {
			defer wg.Done()
			defer func() { <-sem }()
			config := &ssh.ClientConfig{
				User:            "mcs",
				Auth:            []ssh.AuthMethod{ssh.Password("mcs")},
				HostKeyCallback: ssh.InsecureIgnoreHostKey(),
				Timeout:         30 * time.Second,
			}
			c, err := ssh.Dial("tcp", addr, config)
			if err != nil {
				failures.Add(1)
				return
			}
			defer c.Close()
			dir := "/tmp/soak-storm/" + node
			runScript := func(script string) (string, bool) {
				session, err := c.NewSession()
				if err != nil {
					return "", false
				}
				defer session.Close()
				session.Stdin = strings.NewReader(script)
				var stdout strings.Builder
				session.Stdout = &stdout
				if err := session.Run("bash -s"); err != nil {
					return "", false
				}
				return stdout.String(), true
			}
			if _, ok := runScript(phase1Script(node, "nvidia-smi -L", dir)); !ok {
				failures.Add(1)
				return
			}
			if out, ok := runScript(phase2Script(dir)); !ok || !strings.Contains(out, "GPU") {
				failures.Add(1)
			}
		}(node)
	}
	wg.Wait()
	stormElapsed := time.Since(stormStart)

	runtime.GC()
	runtime.ReadMemStats(&m)
	t.Logf("storm: %d sessions (%d concurrent) in %v (%.1f sessions/sec), heap %.1f MB",
		nodeCount, concurrency, stormElapsed, float64(nodeCount)/stormElapsed.Seconds(), float64(m.HeapAlloc)/1e6)

	if n := failures.Load(); n > 0 {
		t.Fatalf("%d of %d concurrent sessions failed", n, nodeCount)
	}
}
