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
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"
)

const twoSourceHealthReport = `[
	{"source":"carbide-hw-health","mode":"Merge","triggeredBy":"probe","observedAt":"2026-08-25T10:00:00Z",
	 "successes":[{"id":"bmc-reachable","target":"10.0.0.1"},{"id":"link-up"}],
	 "alerts":[{"id":"boot-loop","message":"host is boot looping","target":"host-0",
		"classifications":["PreventAllocations"],"inAlertSince":"2026-08-25T09:00:00Z",
		"tenantMessage":"your host is being repaired"}]},
	{"source":"aggregate-host-health","mode":"Replace","alerts":[{"id":"gpu-fallen-off-bus","message":"gpu missing"}]}
]`

func TestMachineHealthReports_RequestAndResponse(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/v2/org/test org/nico/machine/machine-1/health-report" {
			t.Errorf("path = %s", r.URL.Path)
		}
		// A machine id already identifies a site, so NICo takes no siteId here.
		if got := r.URL.Query().Get("siteId"); got != "" {
			t.Errorf("siteId = %q, want the endpoint to be called without one", got)
		}
		fmt.Fprint(w, twoSourceHealthReport)
	})

	reports, err := c.MachineHealthReports(context.Background(), "machine-1")
	if err != nil {
		t.Fatalf("MachineHealthReports: %v", err)
	}
	if len(reports) != 2 {
		t.Fatalf("reports = %#v", reports)
	}
	first := reports[0]
	if first.Source != "carbide-hw-health" || first.Mode != HealthReportModeMerge {
		t.Errorf("report = %#v", first)
	}
	if len(first.Successes) != 2 || first.Successes[0].Target != "10.0.0.1" {
		t.Errorf("successes = %#v", first.Successes)
	}
	// The fixture carries inAlertSince and tenantMessage, which Alert does not
	// model. Decoding must ignore them rather than fail.
	alert := first.Alerts[0]
	if alert.ID != "boot-loop" || alert.Message != "host is boot looping" {
		t.Errorf("alert = %#v", alert)
	}
	if !reflect.DeepEqual(alert.Classifications, []string{"PreventAllocations"}) {
		t.Errorf("classifications = %#v", alert.Classifications)
	}
}

func TestMachineHealthReports_RejectsEmptyMachineID(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})

	if _, err := c.MachineHealthReports(context.Background(), ""); err == nil {
		t.Fatal("expected rejection of an empty machine id")
	}
}

func TestMachineHealthReportsActivity_FlattensAlertsAcrossSources(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, twoSourceHealthReport)
	})
	acts := rackActivities(t, c)

	result, err := executeTestActivity(t, acts.MachineHealthReportsActivity, MachineHealthReportsArgs{
		MachineID: "machine-1", DataHall: "dh1",
	})
	if err != nil {
		t.Fatalf("MachineHealthReportsActivity: %v", err)
	}
	if !result.Success || result.Count != 2 || result.Cluster != "dh1" {
		t.Fatalf("result = %#v", result)
	}
	attrs := toAnyMap(result.Attrs())
	for _, key := range []string{"success", "reports", "count", "alerts"} {
		if _, ok := attrs[key]; !ok {
			t.Errorf("MachineHealthReportsResult.Attrs() missing key %q", key)
		}
	}
	if got := len(result.flatAlerts()); got != 2 {
		t.Errorf("flattened alerts = %d, want 2 across both sources", got)
	}
}

func TestMachineHealthReportsActivity_HealthyOnlyWhenNoSourceAlerts(t *testing.T) {
	for name, payload := range map[string]struct {
		body        string
		wantHealthy bool
	}{
		"no reports at all":       {`[]`, true},
		"successes but no alerts": {`[{"source":"s","successes":[{"id":"ok"}]}]`, true},
		"one source alerting":     {`[{"source":"s","alerts":[{"id":"boot-loop","message":"m"}]}]`, false},
		"second source alerting": {
			`[{"source":"a"},{"source":"b","alerts":[{"id":"x","message":"m"}]}]`, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprint(w, payload.body)
			})
			acts := rackActivities(t, c)

			result, err := executeTestActivity(t, acts.MachineHealthReportsActivity, MachineHealthReportsArgs{
				MachineID: "machine-1", DataHall: "dh1",
			})
			if err != nil {
				t.Fatalf("MachineHealthReportsActivity: %v", err)
			}
			if (len(result.flatAlerts()) == 0) != payload.wantHealthy {
				t.Errorf("alerts = %d, wantHealthy = %v", len(result.flatAlerts()), payload.wantHealthy)
			}
		})
	}
}

// A 404 from the routed data hall is final: no other data hall is consulted.
func TestMachineHealthReportsActivity_UnknownMachineOnRoutedHallIsNonRetryable(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"no such machine"}`)
	})
	otherRequests := 0
	other := restClient(t, func(w http.ResponseWriter, _ *http.Request) {
		otherRequests++
		writeJSON(t, w, []*MachineHealthReport{})
	})
	acts := &activities{halls: []dataHallEntry{
		{cluster: "dh1", siteID: "site-1", client: c},
		{cluster: "dh2", siteID: "site-2", client: other},
	}}

	_, err := executeTestActivity(t, acts.MachineHealthReportsActivity, MachineHealthReportsArgs{
		DataHall: "dh1", MachineID: "missing",
	})
	var applicationError *temporal.ApplicationError
	if !errors.As(err, &applicationError) || !applicationError.NonRetryable() || !strings.Contains(applicationError.Error(), "no such machine") {
		t.Fatalf("error = %v, want non-retryable 404 from dh1", err)
	}
	if otherRequests != 0 {
		t.Fatalf("dh2 requests = %d, want 0", otherRequests)
	}
}

func TestHealthReportStarTypesCoverEveryReachableType(t *testing.T) {
	registered := map[reflect.Type]bool{}
	for _, starType := range healthReportStarTypes() {
		rt := starType.ReflectType()
		if registered[rt] {
			t.Errorf("type %s registered more than once", rt)
		}
		registered[rt] = true
	}
	for _, reachable := range []any{
		MachineHealthReportsResult{},
		MachineHealthReport{},
		HealthProbe{},
	} {
		if rt := reflect.TypeOf(reachable); !registered[rt] {
			t.Errorf("type %s is returned by a health report binding but has no registered StarType", rt)
		}
	}
}

// healthy is reported per source rather than on the aggregate result, since a
// machine can have one source clean and another alerting.
func TestMachineHealthReportAttrs_Keys(t *testing.T) {
	attrs := toAnyMap((&MachineHealthReport{}).Attrs())
	for _, key := range []string{"source", "mode", "triggered_by", "observed_at", "successes", "alerts", "healthy"} {
		if _, ok := attrs[key]; !ok {
			t.Errorf("MachineHealthReport.Attrs() missing key %q", key)
		}
	}
}

// Alert is shared with the machine record, so the health report must read it
// through the same keys rather than growing a parallel surface.
func TestAlertAttrs_CoversHealthReportFields(t *testing.T) {
	attrs := toAnyMap((&Alert{}).Attrs())
	for _, key := range []string{"id", "target", "message", "classifications"} {
		if _, ok := attrs[key]; !ok {
			t.Errorf("Alert.Attrs() missing key %q", key)
		}
	}
}
