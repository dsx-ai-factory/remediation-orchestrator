// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfix

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/bcmsim"
	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	schedule "github.com/dsx-ai-factory/remediation-orchestrator/modules/temporal"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
	minislurm "github.com/dsx-ai-factory/remediation-orchestrator/third_party/slurm"
)

//go:embed example_*.star
var exampleScripts embed.FS

// Populated from the public configuration's Bazel runfile location.
var exampleConfigPath string

const (
	exampleHost        = "worker-1"
	exampleSummary     = "health check failed"
	exampleDrainReason = "Maestro example remediation: " + exampleSummary
	exampleCollection  = "example_remediation_requests"
)

type remediationFixture struct {
	env   *testenv.Environment
	slurm *minislurm.MiniSlurm
	bcm   *bcmObserver
	llm   *exampleLLM
}

type fixtureOptions struct {
	turns         []llmTurn
	rejectPowerOn bool
	hook          testenv.ActivityHook
}

type nodeSnapshot struct {
	States []string `json:"state"`
	Reason string   `json:"reason"`
}

func newRemediationFixture(t *testing.T, options fixtureOptions) *remediationFixture {
	t.Helper()
	image := os.Getenv("MINISLURM_IMAGE")
	if image == "" {
		t.Fatal("MINISLURM_IMAGE must name the locally source-built MiniSlurm image")
	}
	ms := minislurm.NewMiniSlurm("remediation-"+uuid.NewString(), 4, image, 0)
	ms.LoopbackOnly = true
	t.Cleanup(ms.Stop)
	// Cleanup must still be able to release a held job after t.Context is canceled.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	if err := ms.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ms.WaitForReady(90 * time.Second); err != nil {
		t.Fatal(err)
	}
	bcm, err := bcmsim.NewBCMSimulator(t, "example")
	if err != nil {
		t.Fatal(err)
	}
	node, err := bcm.GetNode(exampleHost)
	if err != nil {
		t.Fatal(err)
	}
	f := &remediationFixture{slurm: ms, bcm: &bcmObserver{BCMSimulator: bcm, target: node.UUID, reject: options.rejectPowerOn}, llm: &exampleLLM{turns: options.turns}}
	configPath, err := runfiles.Rlocation(exampleConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	scripts := map[string]string{"fixture.star": fixtureScript}
	for _, name := range []string{"example_entrypoint.star", "example_inventory.star", "example_poller.star", "example_remediation.star"} {
		contents, readErr := exampleScripts.ReadFile(name)
		if readErr != nil {
			t.Fatal(readErr)
		}
		scripts[name] = string(contents)
	}
	postgres, err := dbtest.PostgresConfig(true)
	if err != nil {
		t.Fatal(err)
	}
	postgres.TempDir = t.TempDir()
	f.env, err = testenv.New(ctx, slogt.New(t), testenv.Config{
		TestName: t.Name(), TempDir: t.TempDir(), PostgreSQL: postgres, Timeout: 5 * time.Minute,
		RawTOMLConfig: string(config), Scripts: scripts,
		Simulators: map[string]testenv.Simulator{
			"bcm": testenv.HTTPSimulator{Handler: f.bcm},
			"llm": testenv.HTTPSimulator{Handler: f.llm},
		},
		ModuleConfigs: map[string]string{
			"ssh":          fmt.Sprintf("user = 'root'\npassword = 'minislurm'\ngroup_name = 'root'\nallow_insecure_host_key = true\nknown_hosts_file = ''\ndefault_port = '%d'\n", ms.HostSSHPort),
			"noderegistry": "enable_atomic_sync = true",
		},
		ActivityHook: func(ctx context.Context, name string, attempt int32, args []any) error {
			if name == "slurm/poll_until_last_update_after" {
				if syncErr := f.env.TemporalService.GetClient().ScheduleClient().GetHandle(ctx, slurm.SyncSlurmDBScheduleID).Trigger(ctx, client.ScheduleTriggerOptions{Overlap: enums.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE}); syncErr != nil {
					return syncErr
				}
			}
			if options.hook != nil {
				return options.hook(ctx, name, attempt, args)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.env.Close(); err != nil {
			t.Error(err)
		}
		f.llm.assertConsumed(t)
	})
	// Script uploads register entrypoints; the production reconciler creates
	// their schedules on its next run.
	f.runSchedule(t, moduleloader.SyncModuleSchedulesScheduleID)
	pollerID := schedule.GetScheduleID("", "example_poller.star", "example-remediation-poller")
	if err := f.env.TemporalService.GetClient().ScheduleClient().GetHandle(ctx, pollerID).Pause(ctx, client.SchedulePauseOptions{Note: "composition test invokes poller explicitly"}); err != nil {
		t.Fatal(err)
	}
	f.runSchedule(t, noderegistry.PopulateNodeRegistryScheduleID)
	f.syncSlurm(t)
	f.waitStates(t, "IDLE")
	return f
}

func (f *remediationFixture) runSchedule(t *testing.T, id string) {
	t.Helper()
	run := temporaltest.TriggerScheduledWorkflowRun(t, f.env.Context(), f.env.TemporalService.GetClient(), id)
	if err := run.Get(f.env.Context(), nil); err != nil {
		t.Fatal(err)
	}
}

func (f *remediationFixture) syncSlurm(t *testing.T) {
	t.Helper()
	f.runSchedule(t, slurm.SyncSlurmDBScheduleID)
	var states []string
	var stale bool
	err := f.env.Pool.QueryRow(f.env.Context(), "SELECT scontrol_state, stale FROM slurm_nodes WHERE tenant_uuid = @tenant AND node_id = @node", pgx.NamedArgs{"tenant": tenant.DefaultTenantUUID, "node": exampleHost}).Scan(&states, &stale)
	if err != nil {
		t.Fatal(err)
	}
	actual := f.node(t)
	if stale || !sameStates(states, actual.States) {
		t.Fatalf("Slurm cache = %v stale=%v; controller = %v", states, stale, actual.States)
	}
}

func (f *remediationFixture) start(t *testing.T, script, function string, args map[string]any) client.WorkflowRun {
	t.Helper()
	run, err := f.env.StartWorkflow(script, function, args, nil)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func (f *remediationFixture) submit(t *testing.T) {
	t.Helper()
	run := f.start(t, "example_entrypoint.star", "request_remediation", map[string]any{"hostname": exampleHost, "summary": exampleSummary})
	f.await(t, run)
	f.assertDrained(t)
}

func (f *remediationFixture) remediate(t *testing.T) client.WorkflowRun {
	t.Helper()
	return f.start(t, "example_remediation.star", "remediate_node", map[string]any{"hostname": exampleHost})
}

func (f *remediationFixture) await(t *testing.T, run client.WorkflowRun) {
	t.Helper()
	ctx, cancel := context.WithTimeout(f.env.Context(), 90*time.Second)
	defer cancel()
	if err := run.Get(ctx, nil); err != nil {
		t.Fatal(err)
	}
}

func (f *remediationFixture) request(t *testing.T) map[string]any {
	t.Helper()
	result, _, err := testenv.ExecuteStarlarkFunction[map[string]any](f.env, "fixture.star", "read_request", map[string]any{"hostname": exampleHost})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (f *remediationFixture) seedRequest(t *testing.T, request map[string]any) {
	t.Helper()
	_, _, err := testenv.ExecuteStarlarkFunction[any](f.env, "fixture.star", "seed_request", map[string]any{"hostname": exampleHost, "value": request})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *remediationFixture) node(t *testing.T) nodeSnapshot {
	t.Helper()
	output := f.controller(t, "scontrol", "show", "node", exampleHost, "--json")
	var response struct {
		Nodes []nodeSnapshot `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(output), &response); err != nil || len(response.Nodes) != 1 {
		t.Fatalf("Slurm node response: %s (%v)", output, err)
	}
	return response.Nodes[0]
}

func (f *remediationFixture) controller(t *testing.T, args ...string) string {
	t.Helper()
	output, err := f.slurm.ExecController(append([]string{"timeout", "30s"}, args...)...)
	if err != nil {
		t.Fatalf("controller %v: %v\n%s", args, err, output)
	}
	return output
}

func (f *remediationFixture) waitStates(t *testing.T, states ...string) {
	t.Helper()
	eventually(t, "Slurm state "+strings.Join(states, "+"), func() (bool, error) {
		node := f.node(t)
		return sameStates(node.States, states), fmt.Errorf("last state %v", node.States)
	})
}

func (f *remediationFixture) assertDrained(t *testing.T) {
	t.Helper()
	node := f.node(t)
	if !slices.Contains(node.States, "DRAIN") || node.Reason != exampleDrainReason {
		t.Fatalf("node = %+v, want DRAIN with request reason", node)
	}
}

func (f *remediationFixture) assertBCM(t *testing.T, want string) {
	t.Helper()
	status, err := f.bcm.GetNodeStatus(exampleHost)
	if err != nil {
		t.Fatal(err)
	}
	if status.Status.Status != want {
		t.Fatalf("BCM = %s, want %s", status.Status.Status, want)
	}
}

func sameStates(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func eventually(t *testing.T, description string, check func() (bool, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		ok, diagnostic := check()
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v (%v)", description, ctx.Err(), diagnostic)
		case <-ticker.C:
		}
	}
}

const fixtureScript = `
def read_request(hostname):
    """Read a durable request.

    Args:
        hostname: string, worker hostname.

    Returns:
        any: stored request, or None when absent.
    """
    result = kv.get("example_remediation_requests", hostname)
    return result.value if result.found else None

def seed_request(hostname, value):
    """Write a durable request.

    Args:
        hostname: string, worker hostname.
        value: dict[string:any], request fields.
    """
    kv.set("example_remediation_requests", hostname, value)
`
