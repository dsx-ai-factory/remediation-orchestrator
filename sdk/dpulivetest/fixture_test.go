// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
)

type fixtureUpstream struct {
	nicopb.ForgeClient
	mu           sync.Mutex
	powers, sets int
	assigned     bool
	version      string
	pending      []*nicopb.DpuReprovisioningListResponse_DpuReprovisioningListItem
}

func (u *fixtureUpstream) FindMachinesByIds(_ context.Context, r *nicopb.MachinesByIdsRequest, _ ...grpc.CallOption) (*nicopb.MachineList, error) {
	all := map[string]*nicopb.Machine{
		"host-1": {Id: &nicopb.MachineId{Id: "host-1"}, MachineType: nicopb.MachineType_HOST, State: "Ready", Status: &nicopb.MachineStatus{AssociatedDpuMachineIds: []*nicopb.MachineId{{Id: "dpu-1"}}}},
		"dpu-1":  {Id: &nicopb.MachineId{Id: "dpu-1"}, MachineType: nicopb.MachineType_DPU, State: "Ready", AssociatedHostMachineId: &nicopb.MachineId{Id: "host-1"}, Status: &nicopb.MachineStatus{LastObservationTime: timestamppb.Now()}},
	}
	result := &nicopb.MachineList{}
	for _, id := range r.GetMachineIds() {
		if m := all[id.GetId()]; m != nil {
			result.Machines = append(result.Machines, m)
		}
	}
	return result, nil
}

func (u *fixtureUpstream) FindInstanceByMachineID(context.Context, *nicopb.MachineId, ...grpc.CallOption) (*nicopb.InstanceList, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.assigned {
		return &nicopb.InstanceList{Instances: []*nicopb.Instance{{}}}, nil
	}
	return &nicopb.InstanceList{}, nil
}

func (u *fixtureUpstream) ListDpuWaitingForReprovisioning(context.Context, *nicopb.DpuReprovisioningListRequest, ...grpc.CallOption) (*nicopb.DpuReprovisioningListResponse, error) {
	return &nicopb.DpuReprovisioningListResponse{Dpus: u.pending}, nil
}

func (u *fixtureUpstream) AdminPowerControl(context.Context, *nicopb.AdminPowerControlRequest, ...grpc.CallOption) (*nicopb.AdminPowerControlResponse, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.powers++
	return &nicopb.AdminPowerControlResponse{}, nil
}

func (u *fixtureUpstream) serve(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	defer u.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	var result any
	switch r.URL.Path {
	case "/v2/org/test/nico/machine/host-1":
		result = &nico.Machine{ID: "host-1", SiteID: "11111111-1111-4111-8111-111111111111", Health: &nico.Health{Alerts: []*nico.Alert{{ID: "HostUpdateInProgress", Classifications: []string{"PreventAllocations"}}}}}
	case "/v2/org/test/nico/dpu/dpu-1":
		if r.URL.Query().Get("siteId") != "11111111-1111-4111-8111-111111111111" {
			http.Error(w, "wrong site", 400)
			return
		}
		result = &nico.DpuMachine{ID: "dpu-1", HostMachineID: "host-1", SiteID: r.URL.Query().Get("siteId"), State: "Ready", SoftwareComponents: []nico.DpuMachineSoftwareComponent{{Name: "nic", Version: u.version}}}
	case "/v2/org/test/nico/machine/dpu-1/health-report":
		result = []*nico.MachineHealthReport{{Source: "test-health", ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), Successes: []*nico.HealthProbe{{ID: "network-ready"}}}}
	case "/v2/org/test/nico/machine/host-1/dpu/reprovision":
		if r.Method != http.MethodPatch {
			http.Error(w, "wrong method", 400)
			return
		}
		u.sets++
		w.WriteHeader(http.StatusAccepted)
		return
	default:
		http.Error(w, "unknown upstream path", 404)
		return
	}
	_ = json.NewEncoder(w).Encode(result)
}

type fixtureKubeMock struct {
	cfg                      FixtureConfig
	raw                      string
	replicas                 int
	generation               int
	deletes, patches, scales int
	foreign                  bool
	assigned                 bool
}

func (k *fixtureKubeMock) run(_ context.Context, stdin []byte, args ...string) ([]byte, error) {
	if len(args) < 5 || !slices.Equal(args[:4], []string{"--context", k.cfg.KubeContext, "--namespace", k.cfg.Namespace}) {
		return nil, fmt.Errorf("unscoped Kubernetes command: %v", args)
	}
	args = args[4:]
	var object any
	switch args[0] {
	case "get":
		switch args[1] {
		case "deployment":
			object = map[string]any{"metadata": map[string]any{"uid": k.cfg.DeploymentUID, "resourceVersion": "deployment-version"}, "spec": map[string]any{"replicas": k.replicas, "selector": map[string]any{"matchLabels": map[string]string{"app": "fixture"}}, "template": map[string]any{"spec": map[string]any{"containers": []map[string]any{{"name": k.cfg.Container, "image": "registry.example/test@sha256:" + strings.Repeat("a", 64), "volumeMounts": []map[string]string{{"name": "config-volume"}}}}, "volumes": []map[string]any{{"name": "config-volume", "configMap": map[string]string{"name": k.cfg.ConfigMap}}}}}}}
		case "replicasets":
			object = map[string]any{"items": []any{map[string]any{"metadata": map[string]any{"uid": "replicaset-1", "ownerReferences": []map[string]string{{"uid": k.cfg.DeploymentUID}}}}}}
		case "pods":
			pods := []any{}
			for i := 0; i < k.replicas; i++ {
				pods = append(pods, map[string]any{"metadata": map[string]any{"name": fmt.Sprintf("worker-%d", i), "uid": fmt.Sprintf("pod-%d-%d", k.generation, i), "ownerReferences": []map[string]string{{"uid": "replicaset-1"}}}, "status": map[string]any{"conditions": []map[string]string{{"type": "Ready", "status": "True"}}, "containerStatuses": []map[string]string{{"name": k.cfg.Container, "imageID": "docker-pullable://registry.example/test@sha256:" + strings.Repeat("a", 64)}}}})
			}
			object = map[string]any{"items": pods}
		case "configmap":
			object = map[string]any{"metadata": map[string]string{"uid": k.cfg.ConfigMapUID, "resourceVersion": "config-version"}, "data": map[string]string{k.cfg.ConfigKey: k.raw}}
		default:
			return nil, fmt.Errorf("unexpected resource %v", args)
		}
	case "delete":
		var option struct{ Preconditions struct{ UID string } }
		if json.Unmarshal(stdin, &option) != nil || option.Preconditions.UID != "pod-0-0" {
			return nil, fmt.Errorf("missing exact pod UID precondition")
		}
		k.deletes++
		k.generation++
		return []byte(`{}`), nil
	case "scale":
		k.scales++
		_, err := fmt.Sscanf(args[len(args)-1], "--replicas=%d", &k.replicas)
		if err != nil {
			return nil, err
		}
		k.generation++
		return []byte(`{}`), nil
	case "patch":
		var patch []struct {
			Op, Path string
			Value    json.RawMessage
		}
		if json.Unmarshal(stdin, &patch) != nil || len(patch) < 3 || patch[0].Op != "test" || patch[0].Path != "/metadata/uid" {
			return nil, fmt.Errorf("missing UID-conditional patch")
		}
		if args[1] == "deployment" {
			k.generation++
			return []byte(`{}`), nil
		}
		if len(patch) != 4 || patch[2].Op != "test" {
			return nil, fmt.Errorf("missing config value precondition")
		}
		var expected string
		if json.Unmarshal(patch[2].Value, &expected) != nil || expected != k.raw {
			return nil, fmt.Errorf("config value precondition failed")
		}
		if json.Unmarshal(patch[3].Value, &k.raw) != nil {
			return nil, fmt.Errorf("invalid config patch")
		}
		k.patches++
		return []byte(`{}`), nil
	case "rollout":
		return nil, nil
	default:
		return nil, fmt.Errorf("unexpected command %v", args)
	}
	return json.Marshal(object)
}

func newAdapterFixture(t *testing.T, action, scenario string) (*fixture, *fixtureUpstream, *fixtureKubeMock, Case) {
	t.Helper()
	cfg := fixtureConfig()
	cfg.DeploymentRevision = "sha256:" + strings.Repeat("a", 64)
	cfg.Fixture = FixtureConfig{DataHall: "test-hall", Org: "test", RESTTokenEnv: "DPU_FIXTURE_TEST_TOKEN", KubeContext: "test-context", Namespace: "test-namespace", Deployment: "test-deployment", DeploymentUID: "deployment-1", ConfigMap: "test-config", ConfigMapUID: "config-1", ConfigKey: "config.toml", Container: "maestro", MQTTModule: "mqtt", RESTPublicURL: "https://fixture.example", GRPCPublicAddress: "fixture.example:9443", MQTTPublicURL: "ssl://fixture.example:8883", StateFile: filepath.Join(t.TempDir(), "journal.json"), FailureState: "Failed", FailureCauses: map[string]string{"restart": `{"kind":"test-restart"}`, "firmware": `{"kind":"test-firmware"}`}}
	t.Setenv(cfg.Fixture.RESTTokenEnv, "fixture-only")
	baseline := filepath.Join(t.TempDir(), "baseline.json")
	if err := os.WriteFile(baseline, []byte(`{"topic":"NICO/v1/machine/host-1/state","payload":null,"known_empty":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Fixture.RetainedBaselines = map[string]string{"host-1": baseline}
	upstream := &fixtureUpstream{version: "approved-version"}
	server := httptest.NewTLSServer(http.HandlerFunc(upstream.serve))
	t.Cleanup(server.Close)
	cfg.Fixture.RESTUpstream = server.URL
	f := newFixture(cfg, upstream)
	f.http = server.Client()
	k := &fixtureKubeMock{cfg: cfg.Fixture, replicas: 2}
	k.raw = fmt.Sprintf("[modules.nico]\norg='test'\nenable_dpu_remediation=true\n[[modules.nico.data_halls]]\ncluster='test-hall'\nsite_id='11111111-1111-4111-8111-111111111111'\nrest_base_url='%s'\nadmin_grpc_addr='%s'\n[modules.mqtt]\nbroker_url='%s'\n", cfg.Fixture.RESTPublicURL, cfg.Fixture.GRPCPublicAddress, cfg.Fixture.MQTTPublicURL)
	f.kube.execute = k.run
	return f, upstream, k, fixtureCase(action, scenario)
}

func TestFixturePowerIsScopedAndCounted(t *testing.T) {
	f, u, _, tc := newAdapterFixture(t, "restart", "recovery")
	if _, err := f.operation(t.Context(), AdapterRequest{Operation: "prepare", Case: tc}); err != nil {
		t.Fatal(err)
	}
	proxy := &fixtureCore{f: f}
	req := &nicopb.AdminPowerControlRequest{MachineId: proto.String("foreign"), Action: nicopb.AdminPowerControlRequest_GracefulRestart}
	if _, err := proxy.AdminPowerControl(t.Context(), req); err == nil {
		t.Fatal("foreign target forwarded")
	}
	req.MachineId = proto.String("dpu-1")
	if _, err := proxy.AdminPowerControl(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := proxy.AdminPowerControl(t.Context(), req); err == nil {
		t.Fatal("duplicate action allowed")
	}
	snapshot, err := f.physicalSnapshot(t.Context(), tc)
	if err != nil {
		t.Fatal(err)
	}
	if u.powers != 1 || snapshot.PowerSubmissions != 1 || snapshot.DispatchAttempts != 2 || !snapshot.Ready {
		t.Fatalf("incorrect independent evidence: %+v calls=%d", snapshot, u.powers)
	}
	reloaded := newFixture(f.cfg, u)
	if err = reloaded.loadJournal(); err != nil {
		t.Fatal(err)
	}
	if !reloaded.quarantined || reloaded.powers != 1 {
		t.Fatal("journal lost uncertain dispatch ownership")
	}
	if _, _, err = reloaded.readTarget(); err == nil {
		t.Fatal("restarted fixture allowed new work")
	}
}

func TestFixturePreflightRejectsReassignment(t *testing.T) {
	f, u, _, tc := newAdapterFixture(t, "restart", "recovery")
	if _, err := f.operation(t.Context(), AdapterRequest{Operation: "prepare", Case: tc}); err != nil {
		t.Fatal(err)
	}
	u.assigned = true
	_, err := (&fixtureCore{f: f}).AdminPowerControl(t.Context(), &nicopb.AdminPowerControlRequest{MachineId: proto.String("dpu-1"), Action: nicopb.AdminPowerControlRequest_GracefulRestart})
	if err == nil || u.powers != 0 {
		t.Fatal("assigned upstream received a restart")
	}
}

func TestFixtureNegativeObservationsAndAmbiguousResponse(t *testing.T) {
	for _, scenario := range []string{"assigned", "ambiguous", "wrong_version", "unsuccessful_recovery"} {
		t.Run(scenario, func(t *testing.T) {
			action := "firmware"
			if scenario == "assigned" {
				action = "restart"
			}
			f, u, _, tc := newAdapterFixture(t, action, scenario)
			if _, err := f.operation(t.Context(), AdapterRequest{Operation: "prepare", Case: tc}); err != nil {
				t.Fatal(err)
			}
			proxy := &fixtureCore{f: f}
			if scenario == "assigned" {
				instances, err := proxy.FindInstanceByMachineID(t.Context(), &nicopb.MachineId{Id: tc.HostID})
				if err != nil || len(instances.GetInstances()) != 1 {
					t.Fatal("assigned observation was not injected")
				}
				return
			}
			req := httptest.NewRequest(http.MethodPatch, "/v2/org/test/nico/machine/host-1/dpu/reprovision", strings.NewReader(`{"mode":"Set","acknowledgeAttachedInstance":false}`))
			req.Header.Set("Authorization", "Bearer fixture-only")
			w := httptest.NewRecorder()
			f.serveREST(w, req)
			want := http.StatusAccepted
			if scenario == "ambiguous" {
				want = http.StatusServiceUnavailable
			}
			if w.Code != want || u.sets != 1 || f.sets != 1 {
				t.Fatalf("lost response/count mismatch: status=%d forwarded=%d ledger=%d", w.Code, u.sets, f.sets)
			}
			read := httptest.NewRequest(http.MethodGet, "/v2/org/test/nico/dpu/dpu-1?siteId="+tc.SiteID, nil)
			read.Header.Set("Authorization", "Bearer fixture-only")
			w = httptest.NewRecorder()
			f.serveREST(w, read)
			var inventory nico.DpuMachine
			if json.Unmarshal(w.Body.Bytes(), &inventory) != nil {
				t.Fatal("invalid inventory response")
			}
			if scenario == "wrong_version" && inventory.SoftwareComponents[0].Version == u.version {
				t.Fatal("wrong-version observation not injected")
			}
			if scenario != "wrong_version" && inventory.SoftwareComponents[0].Version != u.version {
				t.Fatal("positive inventory was fabricated")
			}
			if scenario == "unsuccessful_recovery" {
				pending, err := proxy.ListDpuWaitingForReprovisioning(t.Context(), &nicopb.DpuReprovisioningListRequest{})
				if err != nil || len(pending.GetDpus()) != 1 || !pending.GetDpus()[0].GetUpdateFirmware() {
					t.Fatal("pending work not injected")
				}
			}
		})
	}
}

func TestFixtureDeploymentAndDisabledGate(t *testing.T) {
	for _, scenario := range []string{"disabled", "deployment_restart", "worker_failover"} {
		t.Run(scenario, func(t *testing.T) {
			f, _, k, tc := newAdapterFixture(t, "restart", scenario)
			original := k.raw
			if _, err := f.operation(t.Context(), AdapterRequest{Operation: "prepare", Case: tc}); err != nil {
				t.Fatal(err)
			}
			if scenario == "disabled" {
				changed, err := disabledConfig(original, "nico")
				if err != nil || k.raw != changed || k.patches != 1 {
					t.Fatal("test deployment gate was not changed")
				}
				f.relay.baseline = nil
				if _, err = f.operation(t.Context(), AdapterRequest{Operation: "cleanup", Case: tc}); err != nil {
					t.Fatal(err)
				}
				if k.raw != original {
					t.Fatal("cleanup did not restore exact original config")
				}
				return
			}
			if _, err := (&fixtureCore{f: f}).AdminPowerControl(t.Context(), &nicopb.AdminPowerControlRequest{MachineId: proto.String("dpu-1"), Action: nicopb.AdminPowerControlRequest_GracefulRestart}); err != nil {
				t.Fatal(err)
			}
			before, err := f.operation(t.Context(), AdapterRequest{Operation: "inject", Case: tc, WorkerIdentity: "123@worker-0"})
			if err != nil {
				t.Fatal(err)
			}
			after, err := f.operation(t.Context(), AdapterRequest{Operation: "resume", Case: tc})
			if err != nil {
				t.Fatal(err)
			}
			if before.BeforeID == after.AfterID || after.AfterID == "" {
				t.Fatal("disruption did not change instance identity")
			}
			if scenario == "worker_failover" && k.deletes != 1 {
				t.Fatal("wrong worker disruption")
			}
			if scenario == "deployment_restart" && (k.scales != 2 || k.replicas != 2) {
				t.Fatal("original replica count not restored")
			}
		})
	}
}

func TestFixtureControlRejectsUntrustedRequest(t *testing.T) {
	f, _, _, tc := newAdapterFixture(t, "restart", "recovery")
	raw, _ := json.Marshal(AdapterRequest{Operation: "prepare", Case: tc})
	req := httptest.NewRequest(http.MethodPost, "/operation", strings.NewReader(string(raw)))
	w := httptest.NewRecorder()
	f.control(strings.Repeat("x", 32))(w, req)
	if w.Code != http.StatusForbidden || f.active != nil {
		t.Fatal("unauthenticated control mutated fixture")
	}
}
