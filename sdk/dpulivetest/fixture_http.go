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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
)

func (f *fixture) upstreamURL(path, query string) (string, error) {
	base, err := url.Parse(f.cfg.Fixture.RESTUpstream)
	if err != nil {
		return "", err
	}
	base.Path = strings.TrimSuffix(base.Path, "/") + "/v2/org/" + f.cfg.Fixture.Org + "/nico/" + path
	base.RawQuery = query
	return base.String(), nil
}

func (f *fixture) upstream(ctx context.Context, method, path, query string, body []byte, authorization string) (int, []byte, error) {
	address, err := f.upstreamURL(path, query)
	if err != nil {
		return 0, nil, err
	}
	r, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if authorization == "" {
		token := os.Getenv(f.cfg.Fixture.RESTTokenEnv)
		if token == "" {
			return 0, nil, errors.New("fixture REST token unavailable")
		}
		authorization = "Bearer " + token
	}
	r.Header.Set("Authorization", authorization)
	r.Header.Set("Content-Type", "application/json")
	response, err := f.http.Do(r)
	if err != nil {
		return 0, nil, errors.New("upstream NICo transport failed")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4*1024*1024+1))
	if len(raw) > 4*1024*1024 {
		return 0, nil, errors.New("upstream response too large")
	}
	return response.StatusCode, raw, err
}

func (f *fixture) serveREST(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || len(r.Header.Get("Authorization")) <= 7 {
		http.Error(w, "fixture caller authentication required", http.StatusUnauthorized)
		return
	}
	// A slow request upload must not hold the lock needed by cleanup.
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(raw) > 4096 {
		http.Error(w, "invalid fixture body", http.StatusBadRequest)
		return
	}
	if r.Method == http.MethodPatch {
		// Match the restart path's exclusion of cleanup throughout dispatch.
		f.opMu.Lock()
		defer f.opMu.Unlock()
	}
	tc, started, err := f.readTarget()
	if err != nil {
		http.Error(w, "fixture read unavailable", http.StatusServiceUnavailable)
		return
	}
	prefix := "/v2/org/" + f.cfg.Fixture.Org + "/nico/"
	path := strings.TrimPrefix(r.URL.Path, prefix)
	allowed := r.URL.Path != path && (path == "machine/"+tc.HostID || path == "machine/"+tc.HostID+"/dpu/reprovision")
	for _, id := range tc.DpuIDs {
		if path == "dpu/"+id || path == "machine/"+id+"/health-report" {
			allowed = true
		}
	}
	if !allowed {
		http.Error(w, "foreign fixture path", http.StatusForbidden)
		return
	}
	isAction := r.Method == http.MethodPatch && path == "machine/"+tc.HostID+"/dpu/reprovision"
	if r.Method != http.MethodGet && !isAction {
		http.Error(w, "fixture method denied", http.StatusForbidden)
		return
	}
	for key, values := range r.URL.Query() {
		if key != "siteId" || len(values) != 1 || values[0] != tc.SiteID {
			http.Error(w, "fixture query denied", http.StatusForbidden)
			return
		}
	}
	if strings.HasPrefix(path, "dpu/") && r.URL.Query().Get("siteId") != tc.SiteID {
		http.Error(w, "fixture site required", http.StatusForbidden)
		return
	}
	if isAction {
		var request nico.DpuReprovisionRequest
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || request.Mode != "Set" || request.AcknowledgeAttachedInstance {
			http.Error(w, "fixture mutation denied", http.StatusForbidden)
			return
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			http.Error(w, "trailing mutation payload", http.StatusBadRequest)
			return
		}
		if err = f.dispatchGate(r.Context(), tc, "firmware"); err != nil {
			http.Error(w, "fixture dispatch denied", http.StatusPreconditionFailed)
			return
		}
	}
	forwardCtx := r.Context()
	if isAction {
		var cancel context.CancelFunc
		forwardCtx, cancel = context.WithDeadline(forwardCtx, f.cfg.ApprovedUntil)
		defer cancel()
	}
	code, raw, err := f.upstream(forwardCtx, r.Method, path, r.URL.RawQuery, raw, r.Header.Get("Authorization"))
	if err != nil {
		http.Error(w, "upstream fixture transport failed", http.StatusBadGateway)
		return
	}
	if isAction && code == http.StatusAccepted {
		f.mu.Lock()
		f.accepted = true
		f.mu.Unlock()
		if tc.Scenario == "ambiguous" {
			f.recordFault("lost-action-response")
			http.Error(w, "injected lost response after upstream acceptance", http.StatusServiceUnavailable)
			return
		}
	}
	if !isAction && code == http.StatusOK {
		switch {
		case path == "machine/"+tc.HostID && tc.Scenario == "assigned":
			var host nico.Machine
			if json.Unmarshal(raw, &host) != nil {
				http.Error(w, "invalid host", http.StatusBadGateway)
				return
			}
			f.recordFault("assigned-instance")
			host.InstanceID = "fixture-instance"
			host.TenantID = "fixture-tenant"
			raw, err = json.Marshal(host)
		case strings.HasPrefix(path, "dpu/"):
			var dpu nico.DpuMachine
			if json.Unmarshal(raw, &dpu) != nil {
				http.Error(w, "invalid DPU", http.StatusBadGateway)
				return
			}
			if !slices.Contains(tc.DpuIDs, dpu.ID) || dpu.HostMachineID != tc.HostID || dpu.SiteID != tc.SiteID {
				http.Error(w, "upstream scope mismatch", http.StatusBadGateway)
				return
			}
			if !started && tc.Scenario != "stale" {
				dpu.State = f.cfg.Fixture.FailureState
				f.recordFault("failure-state-override")
			}
			if started && tc.Scenario == "wrong_version" {
				for i := range dpu.SoftwareComponents {
					if _, ok := tc.ExpectedVersions[dpu.SoftwareComponents[i].Name]; ok {
						dpu.SoftwareComponents[i].Version = tc.ExpectedVersions[dpu.SoftwareComponents[i].Name] + "-fixture-mismatch"
						f.recordFault("inventory-version-mismatch")
					}
				}
			}
			raw, err = json.Marshal(dpu)
		}
	}
	if err != nil {
		http.Error(w, "fixture response encoding failed", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(raw)
}
