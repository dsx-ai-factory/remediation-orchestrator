// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// SeedRegistryNodes seeds node registry rows (one node per hostname, datacenter
// node ID == hostname), which explicit-node screentest selection resolves
// through.
//
// Nodes are owned by the default tenant (the store resolves the tenant from the
// ambient context, and t.Context() carries none). Multi-tenant tests that need
// per-tenant registry rows must use SeedRegistryNodesForTenant instead.
func SeedRegistryNodes(t *testing.T, env *TestEnvironment, hostnames ...string) {
	t.Helper()
	seedRegistryNodes(t, t.Context(), env, hostnames...)
}

// SeedRegistryNodesForTenant seeds the same registry rows as SeedRegistryNodes
// but owned by tenantUUID. The store resolves the tenant from the ambient
// context, so the tenant must be injected there for explicit-node selection
// under that tenant to resolve.
func SeedRegistryNodesForTenant(t *testing.T, env *TestEnvironment, tenantUUID uuid.UUID, hostnames ...string) {
	t.Helper()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantUUID.String())
	seedRegistryNodes(t, ctx, env, hostnames...)
}

func seedRegistryNodes(t *testing.T, ctx context.Context, env *TestEnvironment, hostnames ...string) {
	t.Helper()
	hostnameToDatacenterNodeID := make(map[string]string, len(hostnames))
	for _, h := range hostnames {
		hostnameToDatacenterNodeID[h] = h
	}
	seedRegistryNodeIDs(t, ctx, env, hostnameToDatacenterNodeID)
}

func seedRegistryNodeIDs(t *testing.T, ctx context.Context, env *TestEnvironment, hostnameToDatacenterNodeID map[string]string) {
	t.Helper()
	nodes := make([]*noderegistry.DatacenterNode, 0, len(hostnameToDatacenterNodeID))
	for hostname, datacenterNodeID := range hostnameToDatacenterNodeID {
		nodes = append(nodes, &noderegistry.DatacenterNode{
			DatacenterNodeID: datacenterNodeID,
			Hostname:         hostname,
		})
	}
	nrStore := noderegistry.NewNodeRegistryStore(env.Pool, nil)
	if _, err := nrStore.SetNodeIdentifiers(ctx, noderegistry.SetNodeIdentifiersArgs{
		Nodes:      nodes,
		SyncSource: registrySeedSource,
	}); err != nil {
		t.Fatalf("Failed to seed node registry: %v", err)
	}
}

const registrySeedSource = "integration-test-seed"

// requireSeededRegistryRecord fails the test unless body is an MCP tool result
// whose only content is the registry record that seedRegistryNodeIDs wrote for
// the tenant. The database sets the two times, so they only have to be set.
func requireSeededRegistryRecord(t *testing.T, body string, tenantUUID uuid.UUID, hostname, datacenterNodeID string) {
	t.Helper()
	// The JSON-RPC message arrives alone or as the data of one SSE event.
	start := strings.Index(body, "{")
	if start < 0 {
		t.Fatalf("no JSON-RPC message in body %s", body)
	}
	var rpc struct {
		Error  json.RawMessage `json:"error"`
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.NewDecoder(strings.NewReader(body[start:])).Decode(&rpc); err != nil {
		t.Fatalf("decode JSON-RPC message: %v, body %s", err, body)
	}
	content := rpc.Result.Content
	if rpc.Error != nil || rpc.Result.IsError || len(content) != 1 || content[0].Type != "text" {
		t.Fatalf("want one text result, got body %s", body)
	}

	var got noderegistry.DatacenterNode
	record := json.NewDecoder(strings.NewReader(content[0].Text))
	record.DisallowUnknownFields()
	if err := record.Decode(&got); err != nil {
		t.Fatalf("decode registry record: %v, text %s", err, content[0].Text)
	}
	if got.UpdatedAt.IsZero() || got.Sync.LastSyncedAt == nil || got.Sync.LastSyncedAt.IsZero() {
		t.Fatalf("registry record has unset times: %s", content[0].Text)
	}
	got.UpdatedAt, got.Sync.LastSyncedAt = time.Time{}, nil
	want := noderegistry.DatacenterNode{
		TenantUUID:       tenantUUID,
		DatacenterNodeID: datacenterNodeID,
		Hostname:         hostname,
		Identifiers:      map[string]*noderegistry.SystemNodeIdentifier{},
		Tags:             []string{},
		Categories:       []string{},
		Sync:             noderegistry.SyncInfo{Status: noderegistry.SyncStatusCurrent, SyncedBy: registrySeedSource},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("registry record = %+v, want %+v, text %s", got, want, content[0].Text)
	}
}
