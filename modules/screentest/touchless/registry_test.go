// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the registry wrapper: identity resolution, absence-as-answer,
// and the ambiguous-identity refusal
package touchless

import (
	"fmt"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

func registryNode(hostname, id string) *noderegistry.DatacenterNode {
	return &noderegistry.DatacenterNode{
		Hostname:         hostname,
		DatacenterNodeID: id,
		Sync:             noderegistry.SyncInfo{Status: noderegistry.SyncStatusCurrent},
	}
}

func staleRegistryNode(hostname, id string) *noderegistry.DatacenterNode {
	node := registryNode(hostname, id)
	node.Sync.Status = noderegistry.SyncStatusStale
	return node
}

// this lookup keys durable evidence: a hostname with no current identity is
// unregistered, and a stale row beside a current one never causes ambiguity
func TestLookupNodeIDsReadsCurrentRowsOnly(t *testing.T) {
	mock := &noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{
		// departed hardware: only a stale mapping remains
		staleRegistryNode("n1", "d-old"),
		// mid-sync reuse: stale and current rows coexist
		staleRegistryNode("n2", "d-departed"),
		registryNode("n2", "d-current"),
	}}
	got, err := newRegistryLookup(mock).LookupNodeIDs(nil, []string{"n1", "n2"})
	if err != nil {
		t.Fatalf("LookupNodeIDs: %v", err)
	}
	if _, resolved := got["n1"]; resolved {
		t.Errorf("ids = %v, want n1 unregistered: a stale-only mapping must not resolve a departed node", got)
	}
	if got["n2"] != "d-current" {
		t.Errorf("ids = %v, want n2 resolved to its current identity without ambiguity", got)
	}
}

func TestLookupNodeIDs(t *testing.T) {
	mock := &noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{
		registryNode("n1", "d-n1"),
		registryNode("n2", "d-n2"),
		// a row without an identity reads as unregistered, not as an error
		registryNode("n3", " "),
		registryNode("uninvolved", "d-x"),
	}}

	got, err := newRegistryLookup(mock).LookupNodeIDs(nil, []string{"n1", "n2", "n3", "n4"})
	if err != nil {
		t.Fatalf("LookupNodeIDs: %v", err)
	}
	want := map[string]string{"n1": "d-n1", "n2": "d-n2"}
	if len(got) != len(want) || got["n1"] != "d-n1" || got["n2"] != "d-n2" {
		t.Errorf("ids = %v, want %v with n3 and n4 absent", got, want)
	}
}

func TestLookupNodeIDsRefusesAmbiguousIdentity(t *testing.T) {
	mock := &noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{
		registryNode("n1", "d-a"),
		registryNode("n1", "d-b"),
	}}

	_, err := newRegistryLookup(mock).LookupNodeIDs(nil, []string{"n1"})
	if err == nil || !strings.Contains(err.Error(), "n1") {
		t.Errorf("two identities for one hostname = %v, want a refusal naming it", err)
	}
}

func TestLookupNodeIDsReadsEveryPage(t *testing.T) {
	count := registryReadChunkSize + 3
	nodes := make([]*noderegistry.DatacenterNode, 0, count)
	hostnames := make([]string, 0, count)
	for i := 0; i < count; i++ {
		hostname := fmt.Sprintf("n%04d", i)
		hostnames = append(hostnames, hostname)
		nodes = append(nodes, registryNode(hostname, "d-"+hostname))
	}
	mock := &noderegistry.MockNodeRegistry{Nodes: nodes}

	got, err := newRegistryLookup(mock).LookupNodeIDs(nil, hostnames)
	if err != nil {
		t.Fatalf("LookupNodeIDs: %v", err)
	}
	if len(got) != count {
		t.Errorf("ids = %d, want all %d across chunks and pages", len(got), count)
	}
}

func TestLookupNodeIDsPropagatesReadErrors(t *testing.T) {
	mock := &noderegistry.MockNodeRegistry{ListNodesWithFiltersErr: errBoom}
	if _, err := newRegistryLookup(mock).LookupNodeIDs(nil, []string{"n1"}); err == nil {
		t.Error("a registry read error was swallowed")
	}
}

// legacyRegistryLookup runs one lookup the way a tick recorded before the
// compact read did, so it reads whole rows
func legacyRegistryLookup(t *testing.T, registry noderegistryModule, hostnames []string) (map[string]string, error) {
	t.Helper()
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.OnGetVersion(compactReadsChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	var got map[string]string
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		got, err = newRegistryLookup(registry).LookupNodeIDs(ctx, hostnames)
		return err
	})
	return got, env.GetWorkflowError()
}

// a lookup reads one row per hostname, never the identifiers beside it: the
// compact read is the registry's ListNodeIDs, not its full-row listing
func TestLookupNodeIDsReadsOnlyHostnameAndID(t *testing.T) {
	t.Parallel()
	counted := &countingRegistry{MockNodeRegistry: noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{registryNode("n1", "d-n1")}}}
	got, err := newRegistryLookup(counted).LookupNodeIDs(nil, []string{"n1"})
	if err != nil || got["n1"] != "d-n1" {
		t.Fatalf("LookupNodeIDs = %v, %v", got, err)
	}
	if counted.compact != 1 || counted.full != 0 {
		t.Errorf("compact reads = %d, full reads = %d, want one compact read and no full read", counted.compact, counted.full)
	}
}

func TestLookupNodeIDsDefaultVersionReadsWholeRows(t *testing.T) {
	t.Parallel()
	counted := &countingRegistry{MockNodeRegistry: noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{registryNode("n1", "d-n1")}}}
	got, err := legacyRegistryLookup(t, counted, []string{"n1"})
	if err != nil || got["n1"] != "d-n1" {
		t.Fatalf("LookupNodeIDs = %v, %v", got, err)
	}
	if counted.full != 1 || counted.compact != 0 {
		t.Errorf("full reads = %d, compact reads = %d, want one full read and no compact read", counted.full, counted.compact)
	}
}

func TestLookupNodeIDsDefaultVersionRefusesNilResult(t *testing.T) {
	t.Parallel()
	if _, err := legacyRegistryLookup(t, &nilResultRegistry{}, []string{"n1"}); err == nil {
		t.Error("a nil registry result was accepted; dereferencing it would kill the workflow")
	}
}

// countingRegistry tells the compact read from the full-row read
type countingRegistry struct {
	noderegistry.MockNodeRegistry
	compact, full int
}

func (c *countingRegistry) ListNodeIDs(ctx workflow.Context, args noderegistry.ListNodeIDsArgs) ([]noderegistry.HostnameNodeID, error) {
	c.compact++
	return c.MockNodeRegistry.ListNodeIDs(ctx, args)
}

func (c *countingRegistry) ListNodesWithFilters(ctx workflow.Context, args noderegistry.ListNodesWithFiltersArgs) (*noderegistry.ListNodesWithFiltersResult, error) {
	c.full++
	return c.MockNodeRegistry.ListNodesWithFilters(ctx, args)
}

// nilResultRegistry models a broken registry answering (nil, nil)
type nilResultRegistry struct{}

func (n *nilResultRegistry) ListNodesWithFilters(_ workflow.Context, _ noderegistry.ListNodesWithFiltersArgs) (*noderegistry.ListNodesWithFiltersResult, error) {
	return nil, nil
}

func (n *nilResultRegistry) ListNodeIDs(_ workflow.Context, _ noderegistry.ListNodeIDsArgs) ([]noderegistry.HostnameNodeID, error) {
	return nil, nil
}
