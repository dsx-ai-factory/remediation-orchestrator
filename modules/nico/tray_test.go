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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

// --- tray reads ---

func TestListTrays_RequestAndResponse(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/v2/org/test org/nico/tray" {
			t.Errorf("path = %s", r.URL.Path)
		}
		query := r.URL.Query()
		for key, want := range map[string]string{
			"siteId":     "site-1",
			"rackName":   "rack-a",
			"type":       TrayTypeCompute,
			"slotId":     "3",
			"pageNumber": "2",
			"pageSize":   "50",
		} {
			if got := query.Get(key); got != want {
				t.Errorf("query %s = %q, want %q", key, got, want)
			}
		}
		fmt.Fprint(w, `[{"id":"tray-1","name":"compute-tray-1","type":"Compute",
			"firmwareVersion":"2.1.0","operationStatus":"Ready","leakStatus":"NoLeak",
			"nvLinkDomainId":"dom-1","position":{"slotId":3,"trayIdx":0,"hostId":1}}]`)
	})

	trays, err := c.ListTrays(context.Background(), ListTraysArgs{
		SiteID: "site-1", RackName: "rack-a", Type: TrayTypeCompute,
		SlotID: 3, PageNumber: 2, PageSize: 50,
	})
	if err != nil {
		t.Fatalf("ListTrays: %v", err)
	}
	if len(trays) != 1 {
		t.Fatalf("trays = %#v", trays)
	}
	tray := trays[0]
	if tray.FirmwareVersion != "2.1.0" || tray.OperationStatus != OperationStatusReady {
		t.Errorf("tray = %#v", tray)
	}
	if tray.Position == nil || tray.Position.SlotID != 3 || tray.Position.HostID != 1 {
		t.Errorf("position = %#v", tray.Position)
	}
	if tray.NVLinkDomainID == nil || *tray.NVLinkDomainID != "dom-1" {
		t.Errorf("nvlink domain = %v", tray.NVLinkDomainID)
	}
}

// A rack not assigned to an NVLink domain reports null, which must stay
// distinguishable from the empty string a missing field would produce.
func TestListTrays_NullNVLinkDomainIsDistinctFromEmpty(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `[{"id":"tray-1","nvLinkDomainId":null},{"id":"tray-2","nvLinkDomainId":""}]`)
	})

	trays, err := c.ListTrays(context.Background(), ListTraysArgs{})
	if err != nil {
		t.Fatalf("ListTrays: %v", err)
	}
	if trays[0].NVLinkDomainID != nil {
		t.Errorf("null domain = %v, want nil", trays[0].NVLinkDomainID)
	}
	if trays[1].NVLinkDomainID == nil || *trays[1].NVLinkDomainID != "" {
		t.Errorf("empty domain = %v, want pointer to empty string", trays[1].NVLinkDomainID)
	}
	attrs := toAnyMap(trays[0].Attrs())
	if attrs["in_nvlink_domain"] == nil {
		t.Error("Tray.Attrs() missing in_nvlink_domain")
	}
}

func TestListTrays_RepeatsComponentAndTrayIDFilters(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if got := query["componentId"]; !reflect.DeepEqual(got, []string{"c1", "c2"}) {
			t.Errorf("componentId = %v, want repeated c1, c2", got)
		}
		fmt.Fprint(w, `[]`)
	})

	if _, err := c.ListTrays(context.Background(), ListTraysArgs{
		Type: TrayTypeNVSwitch, ComponentIDs: []string{"c1", "c2"},
	}); err != nil {
		t.Fatalf("ListTrays: %v", err)
	}
}

func TestGetTray_RequestAndResponse(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test org/nico/tray/tray-1" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("siteId"); got != "site-1" {
			t.Errorf("siteId = %q", got)
		}
		fmt.Fprint(w, `{"id":"tray-1","type":"NVSwitch","operationStatus":"InUse"}`)
	})

	tray, err := c.GetTray(context.Background(), "tray-1", "site-1")
	if err != nil {
		t.Fatalf("GetTray: %v", err)
	}
	if tray.ID != "tray-1" || tray.Type != TrayTypeNVSwitch {
		t.Errorf("tray = %#v", tray)
	}
	if toAnyMap(tray.Attrs())["ready"] == nil {
		t.Error("Tray.Attrs() missing ready")
	}
}

func TestGetTray_NotFound(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"message":"no such tray"}`)
	})

	if _, err := c.GetTray(context.Background(), "missing", "site-1"); err == nil {
		t.Fatal("expected error")
	}
}

func TestValidateTrays_RequestAndResponse(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test org/nico/tray/validation" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("rackId"); got != "rack-1" {
			t.Errorf("rackId = %q", got)
		}
		fmt.Fprint(w, `{"totalDiffs":1,"mismatchCount":1,"matchCount":4,"diffs":[
			{"type":"Mismatch","id":"c1","fieldDiffs":[
				{"fieldName":"firmware_version","expectedValue":"2.1.0","actualValue":"1.0.0"}]}]}`)
	})

	result, err := c.ValidateTrays(context.Background(), ValidateTraysArgs{
		RackID: "rack-1",
	})
	if err != nil {
		t.Fatalf("ValidateTrays: %v", err)
	}
	if result.TotalDiffs != 1 || len(result.Diffs) != 1 {
		t.Fatalf("result = %#v", result)
	}
	if result.Diffs[0].FieldDiffs[0].ActualValue != "1.0.0" {
		t.Errorf("field diff = %#v", result.Diffs[0].FieldDiffs[0])
	}
}

// NICo reports operation and leak status on the validation Component, which the
// rack endpoints do not populate. Both must survive decoding.
func TestValidateTray_DecodesTrayOnlyComponentFields(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test org/nico/tray/tray-1/validation" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"totalDiffs":0,"diffs":[{"type":"Mismatch","actual":
			{"id":"c1","slotId":3,"operationStatus":"Error","leakStatus":"Leaking"}}]}`)
	})

	result, err := c.ValidateTray(context.Background(), "tray-1", "site-1")
	if err != nil {
		t.Fatalf("ValidateTray: %v", err)
	}
	actual := result.Diffs[0].Actual
	if actual.OperationStatus != OperationStatusError || actual.LeakStatus != LeakStatusLeaking {
		t.Errorf("component = %#v", actual)
	}
	if actual.SlotID != 3 {
		t.Errorf("slot_id = %d, want 3 read from the flat validation shape", actual.SlotID)
	}
	attrs := toAnyMap(actual.Attrs())
	for _, key := range []string{"operation_status", "leak_status"} {
		if _, ok := attrs[key]; !ok {
			t.Errorf("Component.Attrs() missing %q", key)
		}
	}
}

// --- filter validation ---

func TestValidateTrayFilter_RejectsDocumentedConflicts(t *testing.T) {
	for name, filter := range map[string]TrayFilter{
		"rack id and name together":   {RackID: "r1", RackName: "rack-a"},
		"rack and tray ids together":  {RackID: "r1", IDs: []string{"t1"}},
		"rack and component together": {RackName: "rack-a", Type: TrayTypeCompute, ComponentIDs: []string{"c1"}},
		"component ids without type":  {ComponentIDs: []string{"c1"}},
		"slot without a rack":         {SlotID: 3},
		"unknown tray type":           {Type: "Nonsense"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateTrayFilter("list_trays", filter); err == nil {
				t.Fatalf("filter %#v accepted, want rejection", filter)
			}
		})
	}
}

func TestValidateTrayFilter_AcceptsValidCombinations(t *testing.T) {
	for name, filter := range map[string]TrayFilter{
		"empty targets everything": {},
		"rack scoped with slot":    {RackName: "rack-a", SlotID: 3},
		"tray ids alone":           {IDs: []string{"t1", "t2"}},
		"component ids with type":  {Type: TrayTypeNVSwitch, ComponentIDs: []string{"c1"}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateTrayFilter("list_trays", filter); err != nil {
				t.Fatalf("filter %#v rejected: %v", filter, err)
			}
		})
	}
}

// --- tray firmware ---

func TestFirmwareUpdateTray_RequestAndResponse(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			t.Errorf("method = %s, want PATCH", r.Method)
		}
		if r.URL.Path != "/v2/org/test org/nico/tray/tray-1/firmware" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["siteId"] != "site-1" || body["version"] != "milestone" {
			t.Errorf("body = %#v", body)
		}
		if _, present := body["overrideVersionCheck"]; present {
			t.Errorf("default overrideVersionCheck must be omitted: %#v", body)
		}
		if _, present := body["filter"]; present {
			t.Error("single-tray request must not carry a filter")
		}
		fmt.Fprint(w, `{"taskIds":["task-1"]}`)
	})

	taskID, err := c.FirmwareUpdateTray(context.Background(), FirmwareUpdateTrayArgs{
		TrayID: "tray-1", SiteID: "site-1", Version: "milestone", Targets: []string{"bmc", "bios"},
	})
	if err != nil {
		t.Fatalf("FirmwareUpdateTray: %v", err)
	}
	if taskID != "task-1" {
		t.Errorf("taskID = %q", taskID)
	}
}

func TestFirmwareUpdateTray_PassesAuthenticationDataThrough(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		authData, ok := body["authenticationData"].(map[string]any)
		if !ok {
			t.Fatalf("authenticationData = %#v, want an object", body["authenticationData"])
		}
		if authData["token"] != "opaque" {
			t.Errorf("authenticationData = %#v", authData)
		}
		fmt.Fprint(w, `{"taskIds":["task-1"]}`)
	})

	if _, err := c.FirmwareUpdateTray(context.Background(), FirmwareUpdateTrayArgs{
		TrayID: "tray-1", AuthenticationData: map[string]any{"token": "opaque"},
	}); err != nil {
		t.Fatalf("FirmwareUpdateTray: %v", err)
	}
}

// An absent authentication_data must leave the field out entirely rather than
// send an empty object NICo would have to interpret.
func TestFirmwareUpdateTray_OmitsEmptyAuthenticationData(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if _, present := body["authenticationData"]; present {
			t.Error("empty authentication data must be omitted")
		}
		fmt.Fprint(w, `{"taskIds":["task-1"]}`)
	})

	if _, err := c.FirmwareUpdateTray(context.Background(), FirmwareUpdateTrayArgs{
		TrayID: "tray-1", AuthenticationData: map[string]any{},
	}); err != nil {
		t.Fatalf("FirmwareUpdateTray: %v", err)
	}
}

func TestFirmwareUpdateTray_RejectsAuthenticationDataOnDPUOnlyUpdate(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})

	_, err := c.FirmwareUpdateTray(context.Background(), FirmwareUpdateTrayArgs{
		TrayID: "tray-1", Version: "milestone", Targets: []string{"dpu"},
		AuthenticationData: map[string]any{"token": "opaque"},
	})
	if err == nil {
		t.Fatal("expected rejection of authentication data on a dpu-only update")
	}
}

// dpu alongside another target is not the DPU-only branch, so authentication
// data stays allowed.
func TestFirmwareUpdateTray_AllowsAuthenticationDataWhenDPUIsNotAlone(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"taskIds":["task-1"]}`)
	})

	if _, err := c.FirmwareUpdateTray(context.Background(), FirmwareUpdateTrayArgs{
		TrayID: "tray-1", Version: "milestone", Targets: []string{"dpu", "bmc"},
		AuthenticationData: map[string]any{"token": "opaque"},
	}); err != nil {
		t.Fatalf("FirmwareUpdateTray: %v", err)
	}
}

func TestFirmwareUpdateTray_RejectsTargetsWithoutVersion(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})

	if _, err := c.FirmwareUpdateTray(context.Background(), FirmwareUpdateTrayArgs{
		TrayID: "tray-1", Targets: []string{"bmc"},
	}); err == nil {
		t.Fatal("expected rejection of targets without version")
	}
}

func TestFirmwareUpdateTrays_FilterAndTaskList(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test org/nico/tray/firmware" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		filter, ok := body["filter"].(map[string]any)
		if !ok {
			t.Fatalf("filter = %#v, want an object", body["filter"])
		}
		if filter["rackName"] != "rack-a" || filter["slotId"] != float64(3) {
			t.Errorf("filter = %#v", filter)
		}
		fmt.Fprint(w, `{"taskIds":["task-1","task-2"]}`)
	})

	taskIDs, err := c.FirmwareUpdateTrays(context.Background(), FirmwareUpdateTraysArgs{
		Filter: TrayFilter{RackName: "rack-a", SlotID: 3}, Version: "milestone",
	})
	if err != nil {
		t.Fatalf("FirmwareUpdateTrays: %v", err)
	}
	if len(taskIDs) != 2 {
		t.Errorf("taskIDs = %v", taskIDs)
	}
}

func TestFirmwareUpdateTrays_EmptyFilterIsOmitted(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if _, present := body["filter"]; present {
			t.Error("an empty filter must be omitted so NICo targets the whole site")
		}
		fmt.Fprint(w, `{"taskIds":["task-1"]}`)
	})

	if _, err := c.FirmwareUpdateTrays(context.Background(), FirmwareUpdateTraysArgs{
		Version: "milestone",
	}); err != nil {
		t.Fatalf("FirmwareUpdateTrays: %v", err)
	}
}

// --- tray power ---

func TestPowerControlTray_RequestAndResponse(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test org/nico/tray/tray-1/power" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["state"] != PowerStateForceCycle {
			t.Errorf("state = %v", body["state"])
		}
		fmt.Fprint(w, `{"taskIds":["task-1"]}`)
	})

	taskID, err := c.PowerControlTray(context.Background(), PowerControlTrayArgs{
		TrayID: "tray-1", State: PowerStateForceCycle,
	})
	if err != nil {
		t.Fatalf("PowerControlTray: %v", err)
	}
	if taskID != "task-1" {
		t.Errorf("taskID = %q", taskID)
	}
}

func TestPowerControlTray_RejectsInvalidState(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})

	if _, err := c.PowerControlTray(context.Background(), PowerControlTrayArgs{
		TrayID: "tray-1", State: "reboot",
	}); err == nil {
		t.Fatal("expected rejection of an invalid power state")
	}
}

func TestPowerControlTrays_FilterAndTaskList(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/org/test org/nico/tray/power" {
			t.Errorf("path = %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"taskIds":["task-1","task-2"]}`)
	})

	taskIDs, err := c.PowerControlTrays(context.Background(), PowerControlTraysArgs{
		Filter: TrayFilter{Type: TrayTypePowerShelf}, State: PowerStateCycle,
	})
	if err != nil {
		t.Fatalf("PowerControlTrays: %v", err)
	}
	if len(taskIDs) != 2 {
		t.Errorf("taskIDs = %v", taskIDs)
	}
}

// --- activities ---

func TestTrayTaskActivitiesReturnNativeTaskIDs(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"taskIds":["task-1"]}`)
	})
	acts := rackActivities(t, c)

	taskID, err := executeTestActivity(t, acts.FirmwareUpdateTrayActivity, FirmwareUpdateTrayArgs{
		DataHall: "dh1",
		TrayID:   "tray-1", SiteID: "site-1",
	})
	if err != nil {
		t.Fatalf("FirmwareUpdateTrayActivity: %v", err)
	}
	if taskID == nil || taskID.TaskID != "task-1" {
		t.Errorf("task id = %v", taskID)
	}

	list, err := executeTestActivity(t, acts.PowerControlTraysActivity, PowerControlTraysArgs{
		DataHall: "dh1",
		SiteID:   "site-1", State: PowerStateCycle,
	})
	if err != nil {
		t.Fatalf("PowerControlTraysActivity: %v", err)
	}
	if !reflect.DeepEqual(list.TaskIDs, []string{"task-1"}) {
		t.Errorf("list = %#v", list)
	}
}

func TestTrayTaskActivitiesRejectEmptySiteID(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(_ http.ResponseWriter, _ *http.Request) {
		t.Error("request must not reach NICo")
	})
	acts := rackActivities(t, c)

	if _, err := executeTestActivity(t, acts.FirmwareUpdateTrayActivity, FirmwareUpdateTrayArgs{
		DataHall: "dh1",
		TrayID:   "tray-1",
	}); err == nil {
		t.Fatal("expected rejection of an empty site id")
	} else {
		assertApplicationError(t, err, nicoAPIErrorType, true)
	}
}

func TestGetTrayActivityClassifiesReadErrors(t *testing.T) {
	for name, status := range map[string]int{
		"bad request": http.StatusBadRequest,
		"not found":   http.StatusNotFound,
		"unavailable": http.StatusServiceUnavailable,
	} {
		t.Run(name, func(t *testing.T) {
			c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "response", status)
			})
			_, err := executeTestActivity(t, rackActivities(t, c).GetTrayActivity,
				GetTrayArgs{DataHall: "dh1", TrayID: "tray-1", SiteID: "site-1"})
			if status < http.StatusInternalServerError {
				assertApplicationError(t, err, nicoAPIErrorType, true)
				return
			}
			if err == nil {
				t.Fatal("GetTrayActivity succeeded, want retryable error")
			}
			var appErr interface{ NonRetryable() bool }
			if errors.As(err, &appErr) && appErr.NonRetryable() {
				t.Fatalf("GetTrayActivity error = %v, want retryable", err)
			}
		})
	}
}

func newTrayReadBindingModule(a *activities) *Module {
	return &Module{
		activities: a,
		listTraysActFn: temporalutil.NewExecuteActivityFunc[ListTraysArgs, ListTraysResult](
			"nico", "list_trays", nil, temporalutil.DefaultFastTimeout,
		),
		getTrayActFn: temporalutil.NewExecuteActivityFunc[GetTrayArgs, GetTrayResult](
			"nico", "get_tray", nil, temporalutil.DefaultFastTimeout,
		),
		validateTraysActFn: temporalutil.NewExecuteActivityFunc[ValidateTraysArgs, ValidateTraysResult](
			"nico", "validate_trays", nil, temporalutil.DefaultFastTimeout,
		),
		validateTrayActFn: temporalutil.NewExecuteActivityFunc[ValidateTrayArgs, ValidateTrayResult](
			"nico", "validate_tray", nil, temporalutil.DefaultFastTimeout,
		),
	}
}

func TestPowerControlTraysBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		filter := body["filter"].(map[string]any)
		if r.Method != http.MethodPatch || r.URL.Path != "/v2/org/test org/nico/tray/power" || body["siteId"] != "site-2" || body["state"] != PowerStateOn || !reflect.DeepEqual(filter["ids"], []any{"tray-a"}) {
			t.Errorf("request path=%s body=%#v", r.URL.Path, body)
		}
		fmt.Fprint(w, `{"taskIds":["task-a"]}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, powerControlTraysActFn: temporalutil.NewExecuteActivityFunc[PowerControlTraysArgs, PowerControlTraysResult](
		"nico", "power_cycle_trays", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.PowerControlTraysActivity, activity.RegisterOptions{Name: "nico/power_cycle_trays"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.power_cycle_trays(\"hall-2\", \"site-2\", state=nico.POWER_STATE_ON, ids=[\"tray-a\"])\n")
	if err != nil {
		t.Fatalf("power_cycle_trays binding: %v", err)
	}
	if got, ok := result.([]any); !ok || !reflect.DeepEqual(got, []any{"task-a"}) || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestPowerControlTrayBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if r.Method != http.MethodPatch || r.URL.Path != "/v2/org/test org/nico/tray/tray-2/power" || body["siteId"] != "site-2" || body["state"] != PowerStateForceOff || body["ruleId"] != "rule-2" || body["overrideReadinessCheck"] != true {
			t.Errorf("request path=%s body=%#v", r.URL.Path, body)
		}
		fmt.Fprint(w, `{"taskIds":["task-2"]}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, powerControlTrayActFn: temporalutil.NewExecuteActivityFunc[PowerControlTrayArgs, PowerControlTrayResult](
		"nico", "power_cycle_tray", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.PowerControlTrayActivity, activity.RegisterOptions{Name: "nico/power_cycle_tray"})
	result, err := executeRackBinding(t, env, m, "def main():\n    return nico.power_cycle_tray(\"hall-2\", \"tray-2\", \"site-2\", state=nico.POWER_STATE_FORCE_OFF, rule_id=\"rule-2\", override_readiness_check=True)\n")
	if err != nil {
		t.Fatalf("power_cycle_tray binding: %v", err)
	}
	if result != "task-2" || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestPowerControlTrayBindingRejectsInvalidIdentityWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"missing tray id": "def main():\n    return nico.power_cycle_tray(\"hall-1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{activities: a, powerControlTrayActFn: temporalutil.NewExecuteActivityFunc[PowerControlTrayArgs, PowerControlTrayResult](
				"nico", "power_cycle_tray", nil, temporalutil.DefaultFastTimeout,
			)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.PowerControlTrayActivity, activity.RegisterOptions{Name: "nico/power_cycle_tray"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("power_cycle_tray succeeded, want identity error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

func TestFirmwareUpdateTraysBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		filter := body["filter"].(map[string]any)
		if r.Method != http.MethodPatch || r.URL.Path != "/v2/org/test org/nico/tray/firmware" || body["siteId"] != "site-2" || body["version"] != "bundle" || body["overrideVersionCheck"] != true {
			t.Errorf("request path=%s body=%#v", r.URL.Path, body)
		}
		if !reflect.DeepEqual(filter["ids"], []any{"tray-a"}) || !reflect.DeepEqual(filter["componentIds"], []any{"comp-a"}) || filter["type"] != TrayTypeCompute || !reflect.DeepEqual(body["authenticationData"], map[string]any{"source": "fixture"}) {
			t.Errorf("preserved fields = %#v", body)
		}
		fmt.Fprint(w, `{"taskIds":["task-a","task-b"]}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, firmwareUpdateTraysActFn: temporalutil.NewExecuteActivityFunc[FirmwareUpdateTraysArgs, FirmwareUpdateTraysResult](
		"nico", "firmware_update_trays", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.FirmwareUpdateTraysActivity, activity.RegisterOptions{Name: "nico/firmware_update_trays"})
	result, err := executeRackBinding(t, env, m, `def main():
    return nico.firmware_update_trays("hall-2", "site-2", ids=["tray-a"], type=nico.TRAY_TYPE_COMPUTE, component_ids=["comp-a"], version="bundle", targets=["bmc"], authentication_data={"source": "fixture"}, rule_id="rule-2", override_version_check=True, override_readiness_check=True)
`)
	if err != nil {
		t.Fatalf("firmware_update_trays binding: %v", err)
	}
	if got, ok := result.([]any); !ok || !reflect.DeepEqual(got, []any{"task-a", "task-b"}) || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestFirmwareUpdateTrayBindingRoutesByDataHall(t *testing.T) {
	var calls atomic.Int32
	client := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if r.Method != http.MethodPatch || r.URL.Path != "/v2/org/test org/nico/tray/tray-2/firmware" || body["siteId"] != "site-2" || body["version"] != "bundle" || body["overrideVersionCheck"] != true {
			t.Errorf("request path=%s body=%#v", r.URL.Path, body)
		}
		if !reflect.DeepEqual(body["authenticationData"], map[string]any{"source": "fixture"}) || !reflect.DeepEqual(body["targets"], []any{"bmc"}) {
			t.Errorf("opaque fields = %#v", body)
		}
		fmt.Fprint(w, `{"taskIds":["task-2"]}`)
	})
	a := &activities{halls: []dataHallEntry{{cluster: "hall-2", siteID: "site-2", client: client}}}
	m := &Module{activities: a, firmwareUpdateTrayActFn: temporalutil.NewExecuteActivityFunc[FirmwareUpdateTrayArgs, FirmwareUpdateTrayResult](
		"nico", "firmware_update_tray", nil, temporalutil.DefaultFastTimeout,
	)}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.FirmwareUpdateTrayActivity, activity.RegisterOptions{Name: "nico/firmware_update_tray"})
	result, err := executeRackBinding(t, env, m, `def main():
    return nico.firmware_update_tray("hall-2", "tray-2", "site-2", version="bundle", targets=["bmc"], authentication_data={"source": "fixture"}, rule_id="rule-2", override_version_check=True, override_readiness_check=True)
`)
	if err != nil {
		t.Fatalf("firmware_update_tray binding: %v", err)
	}
	if result != "task-2" || calls.Load() != 1 {
		t.Fatalf("result=%#v calls=%d", result, calls.Load())
	}
}

func TestFirmwareUpdateTrayBindingRejectsInvalidIdentityWithoutIO(t *testing.T) {
	for name, script := range map[string]string{
		"missing tray id": "def main():\n    return nico.firmware_update_tray(\"hall-1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{activities: a, firmwareUpdateTrayActFn: temporalutil.NewExecuteActivityFunc[FirmwareUpdateTrayArgs, FirmwareUpdateTrayResult](
				"nico", "firmware_update_tray", nil, temporalutil.DefaultFastTimeout,
			)}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.FirmwareUpdateTrayActivity, activity.RegisterOptions{Name: "nico/firmware_update_tray"})
			if _, err := executeRackBinding(t, env, m, script); err == nil {
				t.Fatal("firmware_update_tray succeeded, want identity error")
			}
			if calls.Load() != 0 {
				t.Fatalf("NICo requests = %d, want zero", calls.Load())
			}
		})
	}
}

func TestBatchTraySubmitterBindingsConvertNICoNullToEmptyLists(t *testing.T) {
	for name, script := range map[string]string{
		"firmware_update_trays": "def main():\n    return nico.firmware_update_trays(\"hall-1\", \"site-1\")\n",
		"power_cycle_trays":     "def main():\n    return nico.power_cycle_trays(\"hall-1\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			client := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"taskIds":null}`) })
			a := &activities{halls: []dataHallEntry{{cluster: "hall-1", siteID: "site-1", client: client}}}
			m := &Module{
				activities:               a,
				firmwareUpdateTraysActFn: temporalutil.NewExecuteActivityFunc[FirmwareUpdateTraysArgs, FirmwareUpdateTraysResult]("nico", "firmware_update_trays", nil, temporalutil.DefaultFastTimeout),
				powerControlTraysActFn:   temporalutil.NewExecuteActivityFunc[PowerControlTraysArgs, PowerControlTraysResult]("nico", "power_cycle_trays", nil, temporalutil.DefaultFastTimeout),
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.FirmwareUpdateTraysActivity, activity.RegisterOptions{Name: "nico/firmware_update_trays"})
			env.RegisterActivityWithOptions(a.PowerControlTraysActivity, activity.RegisterOptions{Name: "nico/power_cycle_trays"})
			result, err := executeRackBinding(t, env, m, script)
			if err != nil {
				t.Fatalf("%s binding: %v", name, err)
			}
			if got, ok := result.([]any); !ok || len(got) != 0 {
				t.Fatalf("result=%#v, want non-nil empty list", result)
			}
		})
	}
}

func TestListTraysBindingRoutesByDataHall(t *testing.T) {
	var wrongCalls atomic.Int32
	wrong := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { wrongCalls.Add(1) })
	var selectedCalls atomic.Int32
	selected := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		selectedCalls.Add(1)
		if r.URL.Path != "/v2/org/test org/nico/tray" {
			t.Errorf("path = %q", r.URL.Path)
		}
		want := map[string]string{
			"siteId": "site-2", "rackName": "rack-b", "type": TrayTypeCompute,
			"slotId": "3", "pageNumber": "2", "pageSize": "7",
		}
		for key, value := range want {
			if got := r.URL.Query().Get(key); got != value {
				t.Errorf("query %s = %q, want %q", key, got, value)
			}
		}
		fmt.Fprint(w, `[{"id":"tray-2","name":"selected"}]`)
	})
	a := &activities{halls: []dataHallEntry{
		{cluster: "hall-1", siteID: "site-1", client: wrong},
		{cluster: "hall-2", siteID: "site-2", client: selected},
	}}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.ListTraysActivity, activity.RegisterOptions{Name: "nico/list_trays"})
	result, err := executeRackBinding(t, env, newTrayReadBindingModule(a), `def main():
    return nico.list_trays("hall-2", "site-2", rack_name="rack-b", type=nico.TRAY_TYPE_COMPUTE, slot_id=3, page_number=2, page_size=7)
`)
	if err != nil {
		t.Fatalf("list_trays binding: %v", err)
	}
	trays, ok := result.([]any)
	if !ok || len(trays) != 1 {
		t.Fatalf("list_trays result = %#v", result)
	}
	tray, ok := trays[0].(*Tray)
	if !ok || tray.ID != "tray-2" {
		t.Fatalf("list_trays native tray = %#v", trays[0])
	}
	if wrongCalls.Load() != 0 || selectedCalls.Load() != 1 {
		t.Fatalf("requests: wrong=%d selected=%d", wrongCalls.Load(), selectedCalls.Load())
	}
}

func TestGetTrayBindingRoutesByDataHall(t *testing.T) {
	var wrongCalls atomic.Int32
	wrong := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { wrongCalls.Add(1) })
	var selectedCalls atomic.Int32
	selected := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		selectedCalls.Add(1)
		if r.URL.Path != "/v2/org/test org/nico/tray/tray-2" || r.URL.Query().Get("siteId") != "site-2" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		fmt.Fprint(w, `{"id":"tray-2","name":"selected"}`)
	})
	a := &activities{halls: []dataHallEntry{
		{cluster: "hall-1", siteID: "site-1", client: wrong},
		{cluster: "hall-2", siteID: "site-2", client: selected},
	}}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.GetTrayActivity, activity.RegisterOptions{Name: "nico/get_tray"})
	result, err := executeRackBinding(t, env, newTrayReadBindingModule(a), `def main():
    return nico.get_tray("hall-2", "tray-2", "site-2")
`)
	if err != nil {
		t.Fatalf("get_tray binding: %v", err)
	}
	tray, ok := result.(*Tray)
	if !ok || tray.ID != "tray-2" || tray.Name != "selected" {
		t.Fatalf("get_tray result = %#v", result)
	}
	if _, exists := tray.Attrs()["data_hall"]; exists {
		t.Fatal("get_tray returned fabricated data_hall metadata")
	}
	if wrongCalls.Load() != 0 || selectedCalls.Load() != 1 {
		t.Fatalf("requests: wrong=%d selected=%d", wrongCalls.Load(), selectedCalls.Load())
	}
}

func TestGetTrayBindingRejectsInvalidRoutingWithoutIO(t *testing.T) {
	var calls atomic.Int32
	c := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	a := rackActivities(t, c)
	for name, script := range map[string]string{
		"missing tray id": "def main():\n    return nico.get_tray(\"dh1\", site_id=\"site-1\")\n",
		"empty tray id":   "def main():\n    return nico.get_tray(\"dh1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.GetTrayActivity, activity.RegisterOptions{Name: "nico/get_tray"})
			if _, err := executeRackBinding(t, env, newTrayReadBindingModule(a), script); err == nil {
				t.Fatal("binding succeeded, want error")
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("NICo requests = %d, want zero", calls.Load())
	}
}

func TestValidateTraysBindingRoutesByDataHall(t *testing.T) {
	var wrongCalls atomic.Int32
	wrong := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { wrongCalls.Add(1) })
	var selectedCalls atomic.Int32
	selected := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		selectedCalls.Add(1)
		if r.URL.Path != "/v2/org/test org/nico/tray/validation" {
			t.Errorf("path = %q", r.URL.Path)
		}
		want := map[string]string{
			"siteId": "site-2", "name": "tray-b", "manufacturer": "vendor", "type": TrayTypeCompute,
		}
		for key, value := range want {
			if got := r.URL.Query().Get(key); got != value {
				t.Errorf("query %s = %q, want %q", key, got, value)
			}
		}
		if got := r.URL.Query()["componentId"]; !reflect.DeepEqual(got, []string{"component-1", "component-2"}) {
			t.Errorf("componentId = %#v", got)
		}
		fmt.Fprint(w, `{"totalDiffs":3,"unexpectedCount":2}`)
	})
	a := &activities{halls: []dataHallEntry{
		{cluster: "hall-1", siteID: "site-1", client: wrong},
		{cluster: "hall-2", siteID: "site-2", client: selected},
	}}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.ValidateTraysActivity, activity.RegisterOptions{Name: "nico/validate_trays"})
	result, err := executeRackBinding(t, env, newTrayReadBindingModule(a), `def main():
    return nico.validate_trays("hall-2", "site-2", name="tray-b", manufacturer="vendor", type=nico.TRAY_TYPE_COMPUTE, component_ids=["component-1", "component-2"])
`)
	if err != nil {
		t.Fatalf("validate_trays binding: %v", err)
	}
	validation, ok := result.(*RackValidationResult)
	if !ok || validation.TotalDiffs != 3 || validation.UnexpectedCount != 2 {
		t.Fatalf("validate_trays result = %#v", result)
	}
	if _, exists := validation.Attrs()["success"]; exists {
		t.Fatal("validate_trays returned an envelope")
	}
	if wrongCalls.Load() != 0 || selectedCalls.Load() != 1 {
		t.Fatalf("requests: wrong=%d selected=%d", wrongCalls.Load(), selectedCalls.Load())
	}
}

func TestValidateTrayBindingRoutesByDataHall(t *testing.T) {
	var wrongCalls atomic.Int32
	wrong := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { wrongCalls.Add(1) })
	var selectedCalls atomic.Int32
	selected := rackAPIClient(t, "site-2", func(w http.ResponseWriter, r *http.Request) {
		selectedCalls.Add(1)
		if r.URL.Path != "/v2/org/test org/nico/tray/tray-2/validation" || r.URL.Query().Get("siteId") != "site-2" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		fmt.Fprint(w, `{"totalDiffs":4,"mismatchCount":3}`)
	})
	a := &activities{halls: []dataHallEntry{
		{cluster: "hall-1", siteID: "site-1", client: wrong},
		{cluster: "hall-2", siteID: "site-2", client: selected},
	}}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.ValidateTrayActivity, activity.RegisterOptions{Name: "nico/validate_tray"})
	result, err := executeRackBinding(t, env, newTrayReadBindingModule(a), `def main():
    return nico.validate_tray("hall-2", "tray-2", "site-2")
`)
	if err != nil {
		t.Fatalf("validate_tray binding: %v", err)
	}
	validation, ok := result.(*RackValidationResult)
	if !ok || validation.TotalDiffs != 4 || validation.MismatchCount != 3 {
		t.Fatalf("validate_tray result = %#v", result)
	}
	if _, exists := validation.Attrs()["success"]; exists {
		t.Fatal("validate_tray returned an envelope")
	}
	if wrongCalls.Load() != 0 || selectedCalls.Load() != 1 {
		t.Fatalf("requests: wrong=%d selected=%d", wrongCalls.Load(), selectedCalls.Load())
	}
}

func TestValidateTrayBindingRejectsInvalidRoutingWithoutIO(t *testing.T) {
	var calls atomic.Int32
	c := rackAPIClient(t, "site-1", func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	a := rackActivities(t, c)
	for name, script := range map[string]string{
		"missing tray id": "def main():\n    return nico.validate_tray(\"dh1\", site_id=\"site-1\")\n",
		"empty tray id":   "def main():\n    return nico.validate_tray(\"dh1\", \"\", \"site-1\")\n",
	} {
		t.Run(name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(a.ValidateTrayActivity, activity.RegisterOptions{Name: "nico/validate_tray"})
			if _, err := executeRackBinding(t, env, newTrayReadBindingModule(a), script); err == nil {
				t.Fatal("binding succeeded, want error")
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("NICo requests = %d, want zero", calls.Load())
	}
}

func TestListTraysBindingConvertsNICoNullToEmptyList(t *testing.T) {
	c := rackAPIClient(t, "site-1", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "null")
	})
	a := rackActivities(t, c)
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(a.ListTraysActivity, activity.RegisterOptions{Name: "nico/list_trays"})
	result, err := executeRackBinding(t, env, newTrayReadBindingModule(a), "def main():\n    return nico.list_trays(\"dh1\", \"site-1\")\n")
	if err != nil {
		t.Fatalf("list_trays binding: %v", err)
	}
	trays, ok := result.([]any)
	if !ok || trays == nil || len(trays) != 0 {
		t.Fatalf("list_trays result = %#v, want non-nil empty list", result)
	}
}

// --- star surface ---

func TestTrayStarTypesCoverEveryReachableType(t *testing.T) {
	registered := map[reflect.Type]bool{}
	for _, starType := range trayStarTypes() {
		rt := starType.ReflectType()
		if registered[rt] {
			t.Errorf("type %s registered more than once", rt)
		}
		registered[rt] = true
	}
	for _, reachable := range []any{
		Tray{},
		TrayPosition{},
	} {
		if rt := reflect.TypeOf(reachable); !registered[rt] {
			t.Errorf("type %s is returned by a tray binding but has no registered StarType", rt)
		}
	}
}

func TestTrayAttrs_Keys(t *testing.T) {
	required := map[string][]string{
		"Tray":         {"id", "firmware_version", "operation_status", "leak_status", "position", "ready"},
		"TrayPosition": {"slot_id", "tray_idx", "host_id"},
	}
	actual := map[string]map[string]interface{}{
		"Tray":         toAnyMap((&Tray{}).Attrs()),
		"TrayPosition": toAnyMap((&TrayPosition{}).Attrs()),
	}
	for typeName, keys := range required {
		if len(actual[typeName]) == 0 {
			t.Errorf("%s.Attrs() is empty", typeName)
		}
		for _, key := range keys {
			if _, ok := actual[typeName][key]; !ok {
				t.Errorf("%s.Attrs() missing key %q", typeName, key)
			}
		}
	}
}
