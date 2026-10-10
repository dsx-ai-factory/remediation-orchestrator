// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestReadDpuRecoveryVerifiesHostScopeAndOnlyReads(t *testing.T) {
	tests := []struct {
		name, action, wantError                                                                                        string
		assigned, unprotected, extraDpu, badRelation, badSite, pending, topOnly, both, missingRelation, conflictingTop bool
	}{
		{name: "restart snapshot", action: "restart"},
		{name: "top-level association", action: "restart", topOnly: true},
		{name: "both associations", action: "restart", both: true},
		{name: "missing association", action: "restart", missingRelation: true, wantError: "host relation"},
		{name: "conflicting top-level association", action: "restart", conflictingTop: true, wantError: "host relation"},
		{name: "firmware snapshot", action: "firmware", pending: true},
		{name: "assigned host", action: "restart", assigned: true, wantError: "assigned-host recovery"},
		{name: "lost allocation exclusion", action: "restart", unprotected: true, wantError: "allocation exclusion"},
		{name: "firmware must cover all DPUs", action: "firmware", extraDpu: true, wantError: "complete authoritative host DPU set"},
		{name: "changed association", action: "restart", badRelation: true, wantError: "host relation"},
		{name: "changed site", action: "restart", badSite: true, wantError: "host identity or site"},
		{name: "restart overlaps firmware", action: "restart", pending: true, wantError: "pending firmware work"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			conn, err := grpc.NewClient("passthrough:///unused", grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})),
				grpc.WithUnaryInterceptor(func(_ context.Context, method string, _ any, response any, _ *grpc.ClientConn, _ grpc.UnaryInvoker, _ ...grpc.CallOption) error {
					switch method {
					case nicopb.Forge_FindMachinesByIds_FullMethodName:
						host := &nicopb.Machine{Id: &nicopb.MachineId{Id: "host-1"}, MachineType: nicopb.MachineType_HOST, State: "Ready", Status: &nicopb.MachineStatus{AssociatedDpuMachineIds: []*nicopb.MachineId{{Id: "dpu-1"}}}}
						dpu := &nicopb.Machine{Id: &nicopb.MachineId{Id: "dpu-1"}, MachineType: nicopb.MachineType_DPU, State: "Ready", Status: &nicopb.MachineStatus{AssociatedHostMachineId: &nicopb.MachineId{Id: "host-1"}, LastObservationTime: timestamppb.New(now)}}
						if tt.topOnly || tt.both {
							dpu.AssociatedHostMachineId = &nicopb.MachineId{Id: "host-1"}
						}
						if tt.topOnly || tt.missingRelation {
							dpu.Status.AssociatedHostMachineId = nil
						}
						if tt.conflictingTop {
							dpu.AssociatedHostMachineId = &nicopb.MachineId{Id: "other-host"}
						}
						if tt.extraDpu {
							host.Status.AssociatedDpuMachineIds = append(host.Status.AssociatedDpuMachineIds, &nicopb.MachineId{Id: "dpu-2"})
						}
						if tt.badRelation {
							dpu.Status.AssociatedHostMachineId.Id = "other-host"
						}
						response.(*nicopb.MachineList).Machines = []*nicopb.Machine{host, dpu}
					case nicopb.Forge_FindInstanceByMachineID_FullMethodName:
					case nicopb.Forge_ListDpuWaitingForReprovisioning_FullMethodName:
						if tt.pending {
							response.(*nicopb.DpuReprovisioningListResponse).Dpus = []*nicopb.DpuReprovisioningListResponse_DpuReprovisioningListItem{{Id: &nicopb.MachineId{Id: "dpu-1"}, RequestedAt: timestamppb.New(now), UpdateFirmware: true}}
						}
					default:
						t.Errorf("unexpected or mutating RPC %s", method)
					}
					return nil
				}))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			admin := &adminClient{connect: func() (*grpc.ClientConn, nicopb.ForgeClient, error) { return conn, nicopb.NewForgeClient(conn), nil }}
			rest := restClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Fatalf("observer issued mutating HTTP request %s", r.Method)
				}
				var value any
				switch r.URL.Path {
				case "/v2/org/test/nico/machine/host-1":
					host := &Machine{ID: "host-1", SiteID: "site-1", Status: "Ready", Health: &Health{Alerts: []*Alert{{ID: "HostUpdateInProgress", Classifications: []string{"PreventAllocations"}}}}}
					if tt.assigned {
						host.InstanceID = "instance-1"
					}
					if tt.unprotected {
						host.Health = nil
					}
					if tt.badSite {
						host.SiteID = "other-site"
					}
					value = host
				case "/v2/org/test/nico/dpu/dpu-1":
					if r.URL.Query().Get("siteId") != "site-1" {
						t.Error("inventory lookup used wrong site")
					}
					value = &DpuMachine{ID: "dpu-1", SiteID: "site-1", HostMachineID: "host-1", SoftwareComponents: []DpuMachineSoftwareComponent{{Name: "nic", Version: "approved-version"}}}
				case "/v2/org/test/nico/machine/dpu-1/health-report":
					value = recoveryTestSample(now).Dpus[0].HealthReports
				default:
					t.Errorf("unexpected HTTP read %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if encodeErr := json.NewEncoder(w).Encode(value); encodeErr != nil {
					t.Error(encodeErr)
				}
			})
			acts := &activities{dpuRemediationEnabled: true, halls: []dataHallEntry{{cluster: "dh1", siteID: "site-1", admin: admin, client: rest}}}
			args := recoveryTestArgs(tt.action)
			if args.FirmwareRequest != nil {
				args.FirmwareRequest.SubmittedAt = now.Add(-time.Second)
				args.FirmwareRequest.AcceptedAt = now
			}
			sample, err := acts.ReadDpuRecoveryActivity(t.Context(), args)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("error=%v want=%s", err, tt.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if sample.HostState != "Ready" || len(sample.Dpus) != 1 || sample.Dpus[0].Pending != tt.pending || sample.Dpus[0].Versions["nic"] != "approved-version" || (tt.pending && (!sample.Dpus[0].PendingRequestedAt.Equal(now) || !sample.Dpus[0].PendingFirmware)) {
				t.Fatalf("snapshot=%+v", sample)
			}
		})
	}
}
