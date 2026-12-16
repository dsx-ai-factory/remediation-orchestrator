// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

type trafficErrorStore struct {
	store.Store
}

func (trafficErrorStore) UpdateVersionTrafficPercentage(context.Context, uuid.UUID, store.ScriptVersionDesignation, int, string) error {
	return errors.New("traffic storage unavailable")
}

func TestUpdateVersionPercentageStatusCodes(t *testing.T) {
	for _, test := range []struct {
		name, percentage, designation, message string
		storeFailure                           bool
		wantStatus                             int
	}{
		{name: "negative percentage", percentage: "-1", designation: "latest", wantStatus: http.StatusBadRequest, message: "must be 0-100"},
		{name: "percentage above 100", percentage: "101", designation: "stable", wantStatus: http.StatusBadRequest, message: "must be 0-100"},
		{name: "missing complement", percentage: "50", designation: "latest", wantStatus: http.StatusConflict, message: "complement version not found"},
		{name: "zero without complement", percentage: "0", designation: "latest", wantStatus: http.StatusConflict, message: "complement version not found"},
		{name: "full traffic", percentage: "100", designation: "latest", wantStatus: http.StatusSeeOther},
		{name: "storage failure", percentage: "100", designation: "latest", storeFailure: true, wantStatus: http.StatusInternalServerError, message: "traffic storage unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ss, mockStore, mux := setupScriptServerTest(t)
			first, err := mockStore.AddNewScript(t.Context(), "traffic.star", "first version", "test")
			if err != nil {
				t.Fatal(err)
			}
			latest, err := mockStore.AddNewScript(t.Context(), first.Name, "second version", "test")
			if err != nil {
				t.Fatal(err)
			}
			if err = mockStore.UpdateVersionTrafficPercentage(t.Context(), latest.ID, store.ScriptVersionDesignationLatest, 100, "test"); err != nil {
				t.Fatal(err)
			}
			beforeStable, beforeLatest, err := mockStore.GetStableAndLatestVersions(t.Context(), first.Name)
			if err != nil {
				t.Fatal(err)
			}
			if test.storeFailure {
				ss.m.Store = trafficErrorStore{Store: mockStore}
			}
			scriptID := latest.ID
			if test.designation == "stable" {
				scriptID = first.ID
			}
			form := url.Values{"percentage": {test.percentage}, "designation": {test.designation}}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/script/version/"+scriptID.String()+"/update-percentage", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != test.wantStatus || !strings.Contains(rec.Body.String(), test.message) {
				t.Fatalf("response = %d %q, want %d containing %q", rec.Code, rec.Body.String(), test.wantStatus, test.message)
			}
			if rec.Code >= http.StatusBadRequest {
				afterStable, afterLatest, err := mockStore.GetStableAndLatestVersions(t.Context(), first.Name)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(beforeStable, afterStable) || !reflect.DeepEqual(beforeLatest, afterLatest) {
					t.Fatal("rejected update changed the traffic split")
				}
			}
		})
	}
}
