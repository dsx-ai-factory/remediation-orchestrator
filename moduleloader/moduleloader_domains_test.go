// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

type domainsTestConfigGetter struct {
	configTOML string
}

func (g domainsTestConfigGetter) GetDynamicConfigSnapshot(context.Context, string) (*tenant.ConfigSnapshot, error) {
	return &tenant.ConfigSnapshot{ConfigTOML: g.configTOML}, nil
}

func (g domainsTestConfigGetter) GetDynamicConfigSnapshotByRef(ctx context.Context, tenantID string, _ tenant.ConfigRef) (*tenant.ConfigSnapshot, error) {
	return g.GetDynamicConfigSnapshot(ctx, tenantID)
}

func TestDynamicDomainsLoadsWithTopologyProvider(t *testing.T) {
	t.Parallel()

	const kubernetesConfig = `
[modules.kubernetes]
kube_config_path = "/tmp/kubeconfig"
sync_nodes_interval = "1h"
`
	for _, tc := range []struct {
		name   string
		config string
	}{
		{name: "slurm", config: dynamicSlurmTestConfig},
		{name: "kubernetes", config: kubernetesConfig},
		{name: "both", config: dynamicSlurmTestConfig + kubernetesConfig},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parsed, err := NewConfigFromTOML(tc.config)
			if err != nil {
				t.Fatal(err)
			}
			infra := NoopModuleInfra()
			infra.TenantWorkflowExecutor = workflowexec.NewTenantExecutor(workflowexec.ModeMulti)
			rt, features, err := constructRuntimeFromParsedTOML(slogt.New(t), parsed, infra)
			if err != nil {
				t.Fatal(err)
			}
			domainFeatures, ok := features["domains"]
			if !ok {
				t.Fatal("domains is missing from the tenant runtime")
			}
			for _, name := range []string{"get_nodes", "get_racks", "get_domain", "set_domain", "list_domains", "cancel_workflows"} {
				if _, ok := domainFeatures.Activities.Get(name); !ok {
					t.Errorf("domains/%s is not registered for dynamic dispatch", name)
				}
			}
			if _, err := rt.LoadScript(&scriptrt.Script{
				Name: "domain_bindings.star",
				Contents: `
def main():
    return domains.get_nodes("rack-a-01")
`,
			}); err != nil {
				t.Fatalf("load script using domains: %v", err)
			}
		})
	}
}

func TestDynamicDomainsSkipsWithoutTopologyProvider(t *testing.T) {
	t.Parallel()
	parsed, err := NewConfigFromTOML("")
	if err != nil {
		t.Fatal(err)
	}
	_, features, err := constructRuntimeFromParsedTOML(slogt.New(t), parsed, NoopModuleInfra())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := features["domains"]; ok {
		t.Fatal("domains should not load without a topology provider")
	}
}

func TestDynamicDomainsRequiresConfiguredProviderDependencies(t *testing.T) {
	t.Parallel()
	config := strings.Replace(dynamicSlurmTestConfig, "[modules.history]", "", 1)
	parsed, err := NewConfigFromTOML(config)
	if err != nil {
		t.Fatal(err)
	}
	loader := modules.NewLoader(moduleSpecs(parsed, NoopModuleInfra())...)
	_, err = loader.LoadByName("domains")
	if !errors.Is(err, modules.ErrDependencyNotConfigured) || !strings.Contains(err.Error(), "history") {
		t.Fatalf("LoadByName(domains) error = %v, want missing history dependency", err)
	}
}

func TestDynamicDomainsRuntimeSkipsWithMissingSlurmDependency(t *testing.T) {
	t.Parallel()
	config := strings.Replace(dynamicSlurmTestConfig, "[modules.history]", "", 1)
	parsed, err := NewConfigFromTOML(config)
	if err != nil {
		t.Fatal(err)
	}
	// Unlike LoadByName, the production LoadAll path skips missing dependencies.
	rt, features, err := constructRuntimeFromParsedTOML(slogt.New(t), parsed, NoopModuleInfra())
	if err != nil {
		t.Fatalf("constructRuntimeFromParsedTOML failed: %v", err)
	}
	for _, name := range []string{"slurm", "domains"} {
		if _, ok := features[name]; ok {
			t.Errorf("%s should not load without the Slurm history dependency", name)
		}
	}
	_, err = rt.LoadScript(&scriptrt.Script{
		Name: "missing_domain_bindings.star",
		Contents: `
def main():
    return domains.get_nodes("rack-a-01")
`,
	})
	if err == nil || !strings.Contains(err.Error(), "undefined: domains") {
		t.Fatalf("LoadScript error = %v, want undefined: domains", err)
	}
}

func TestDynamicDomainsRejectsInvalidPreferredProvider(t *testing.T) {
	t.Parallel()
	config := strings.Replace(dynamicSlurmTestConfig, `sync_interval = "1h"`, `sync_interval = "invalid"`, 1) + `
[modules.kubernetes]
kube_config_path = "/tmp/kubeconfig"
sync_nodes_interval = "1h"
`
	parsed, err := NewConfigFromTOML(config)
	if err != nil {
		t.Fatal(err)
	}
	loader := modules.NewLoader(moduleSpecs(parsed, NoopModuleInfra())...)
	_, err = loader.LoadByName("domains")
	if err == nil || !strings.Contains(err.Error(), "sync interval") {
		t.Fatalf("LoadByName(domains) error = %v, want invalid Slurm config instead of selecting Kubernetes", err)
	}
}

func TestDynamicDomainsQueriesAreTenantScoped(t *testing.T) {
	const config = dynamicSlurmTestConfig + `
[modules.slurm.rack_naming_pattern]
node_id_pattern = '^(rack-[a-z]+)-([0-9]+)$'
rack_name_match_group = 1
node_index_match_group = 2
nodes_per_rack = 3

[modules.kubernetes]
kube_config_path = "/tmp/unused-kubeconfig"
sync_nodes_interval = "1h"
`
	infra := NoopModuleInfra()
	infra.Logger = slogt.New(t)
	infra.Pool = dbtest.NewMaestroTestDB(t)
	infra.TenantWorkflowExecutor = workflowexec.NewTenantExecutor(workflowexec.ModeMulti)
	rt, err := ConstructRuntimeFromTOML(infra.Logger, config, infra.TenantWorkflowExecutor)
	if err != nil {
		t.Fatal(err)
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	env.RegisterDynamicActivity(DynamicActivityDefinition(domainsTestConfigGetter{configTOML: config}, infra), activity.DynamicRegisterOptions{})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: time.Minute,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
		})
		type tenantCheck struct {
			ctx     workflow.Context
			session *scriptrt.Session
		}
		var checks []tenantCheck
		for i, id := range []string{"00000000-0000-0000-0000-0000000000aa", "00000000-0000-0000-0000-0000000000bb"} {
			tenantCtx := tenantcontext.WithTenantUUID(ctx, id)
			tenantCtx = tenantcontext.WithTenantID(tenantCtx, fmt.Sprintf("tenant-%d", i))
			nodes := []string{"rack-a-01", "rack-a-02"}
			if i == 1 {
				nodes = append(nodes, "rack-a-03")
			}
			pattern := fmt.Sprintf("rack-a-[01-%02d]", len(nodes))
			topology := slurm.Topology{Blocks: []*slurm.Block{slurm.NewBlock(0, "block-a", pattern, nodes)}}
			if err := workflow.ExecuteActivity(tenantCtx, "slurm/write_topology_to_db", topology).Get(tenantCtx, nil); err != nil {
				return err
			}
			session, err := rt.LoadScript(&scriptrt.Script{
				Name: "domain_queries.star",
				Contents: fmt.Sprintf(`
def write():
    return domains.set("rack-a", state="healthy", metadata={"owner": %q})

def verify():
    nodes = domains.get_nodes("rack-a-01")
    if len(nodes) != %d:
        fail("incorrect tenant topology: " + str(nodes))
    if domains.get("rack-a").metadata["owner"] != %q:
        fail("domain state crossed tenant boundaries")
    if domains.list() != ["rack-a"]:
        fail("incorrect domain list")
    racks = domains.get_racks("rack-a")
    if len(racks) != 1 or sorted(racks[0].hostnames) != sorted(nodes):
        fail("rack membership disagrees with domain membership")
    result = domains.perform("rack-a-01", lambda node: node, exclude_triggering=False)
    if sorted(result.succeeded) != sorted(nodes) or result.failed:
        fail("domain operation used incorrect membership")

def missing():
    return domains.get_nodes("missing-node")
`, id, len(nodes), id),
			})
			if err != nil {
				return err
			}
			write, err := session.GetGlobal("write")
			if err != nil {
				return err
			}
			if _, err := session.Execute(write, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(tenantCtx)); err != nil {
				return err
			}
			checks = append(checks, tenantCheck{ctx: tenantCtx, session: session})
		}
		// Read both tenants after both writes so a missing tenant filter cannot
		// pass by reading a value immediately after it was written.
		for _, check := range checks {
			verify, err := check.session.GetGlobal("verify")
			if err != nil {
				return err
			}
			if _, err = check.session.Execute(verify, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(check.ctx)); err != nil {
				return err
			}
			missing, err := check.session.GetGlobal("missing")
			if err != nil {
				return err
			}
			_, err = check.session.Execute(missing, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(check.ctx))
			if err == nil || !strings.Contains(err.Error(), "hostname missing-node not in topology") {
				return fmt.Errorf("missing hostname lookup error = %v", err)
			}
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("dynamic domain query workflow failed: %v", err)
	}
}
