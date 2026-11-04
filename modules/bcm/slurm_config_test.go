// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bcm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestIsSlurmConfigFrozen(t *testing.T) {
	const controller = "11111111-1111-1111-1111-111111111111"
	const clusters = `[{"childType":"SlurmWlmCluster","etc":"/slurm/test","primaryServer":"` + controller + `"}]`
	const frozen = `[{"ref_device_uuid":"` + controller + `","path":"/slurm/test/slurm.conf","frozen":true}]`
	for _, tt := range []struct {
		name         string
		configFrozen bool
		clusters     string
		files        string
		failCall     string
		want         bool
		wantErr      bool
	}{
		{name: "frozen", clusters: clusters, files: frozen, want: true},
		{name: "configured frozen", configFrozen: true, want: true},
		{name: "unfrozen", clusters: clusters, files: `[{"ref_device_uuid":"` + controller + `","path":"/slurm/test/slurm.conf","frozen":false}]`},
		{name: "no Slurm cluster", clusters: `[]`, wantErr: true},
		{name: "multiple Slurm clusters", clusters: `[{"childType":"SlurmWlmCluster"},{"childType":"SlurmWlmCluster"}]`, wantErr: true},
		{name: "missing controller", clusters: `[{"childType":"SlurmWlmCluster","etc":"/slurm/test"}]`, wantErr: true},
		{name: "missing directory", clusters: `[{"childType":"SlurmWlmCluster","primaryServer":"` + controller + `"}]`, wantErr: true},
		{name: "missing file", clusters: clusters, files: `[]`, wantErr: true},
		{name: "missing frozen field", clusters: clusters, files: `[{"ref_device_uuid":"` + controller + `","path":"/slurm/test/slurm.conf"}]`, wantErr: true},
		{name: "wrong file", clusters: clusters, files: `[{"ref_device_uuid":"` + controller + `","path":"/other/slurm.conf","frozen":false}]`, wantErr: true},
		{name: "wrong controller", clusters: clusters, files: `[{"ref_device_uuid":"other","path":"/slurm/test/slurm.conf","frozen":false}]`, wantErr: true},
		{name: "ambiguous files", clusters: clusters, files: `[{"ref_device_uuid":"` + controller + `","path":"/slurm/test/slurm.conf","frozen":true},{"ref_device_uuid":"` + controller + `","path":"/slurm/test/slurm.conf","frozen":false}]`, wantErr: true},
		{name: "cluster RPC fails", failCall: "getWlmClusters", wantErr: true},
		{name: "file RPC fails", clusters: clusters, failCall: "getFileWriteInfo", wantErr: true},
		{name: "malformed cluster response", clusters: `{`, wantErr: true},
		{name: "malformed file response", clusters: clusters, files: `{`, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req BCMRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				calls = append(calls, req.Call)
				if req.Call == tt.failCall {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				switch req.Call {
				case "getWlmClusters":
					if req.Service != "cmjob" || !reflect.DeepEqual(req.Args, []interface{}{}) {
						t.Errorf("unexpected cluster request: %+v", req)
					}
					fmt.Fprint(w, tt.clusters)
				case "getFileWriteInfo":
					wantArgs := []interface{}{[]interface{}{controller}, []interface{}{"/slurm/test/slurm.conf"}, false}
					if req.Service != "cmdevice" || !reflect.DeepEqual(req.Args, wantArgs) {
						t.Errorf("unexpected file request: %+v", req)
					}
					fmt.Fprint(w, tt.files)
				default:
					t.Errorf("unexpected RPC: %s", req.Call)
					http.Error(w, "unexpected RPC", http.StatusBadRequest)
				}
			}))
			defer server.Close()
			bcma := &bcmActivities{cachedClient: server.Client(), baseURL: server.URL, config: ModuleConfig{SlurmConfigFrozen: tt.configFrozen}}
			result, err := bcma.isSlurmConfigFrozen(context.Background(), isSlurmConfigFrozenArgs{})
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr = %v", err, tt.wantErr)
			}
			if err == nil && (result == nil || result.Frozen != tt.want) {
				t.Fatalf("result = %+v, want Frozen = %v", result, tt.want)
			}
			wantCalls := []string{"getWlmClusters", "getFileWriteInfo"}
			if tt.configFrozen {
				wantCalls = nil
			}
			if err == nil && !reflect.DeepEqual(calls, wantCalls) {
				t.Fatalf("calls = %v", calls)
			}
		})
	}
}
