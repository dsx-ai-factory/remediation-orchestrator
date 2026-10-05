// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"strings"
	"testing"

	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

func TestDefaultMaintenanceRequestGVR(t *testing.T) {
	gvr := DefaultMaintenanceRequestGVR()
	if gvr.Group != "nvsentinel.dgxc.nvidia.com" || gvr.Version != "v1" || gvr.Resource != "maintenancerequests" {
		t.Fatalf("DefaultMaintenanceRequestGVR() = %s/%s/%s", gvr.Group, gvr.Version, gvr.Resource)
	}
}

func TestMaintenanceRequestObject(t *testing.T) {
	object, err := maintenanceRequestObject(
		"planned-worker-01",
		map[string]any{
			"version":                 1,
			"agent":                   "maestro",
			"componentClass":          "node",
			"checkName":               "planned-maintenance",
			"isFatal":                 false,
			"isHealthy":               false,
			"message":                 "planned maintenance",
			"recommendedAction":       "CUSTOM",
			"customRecommendedAction": "external-remediation",
			"nodeName":                "worker-01",
		},
		"2026-10-02T03:00:00Z",
	)
	if err != nil {
		t.Fatalf("maintenanceRequestObject() error = %v", err)
	}

	if got := object.GetAPIVersion(); got != "nvsentinel.dgxc.nvidia.com/v1" {
		t.Fatalf("apiVersion = %q, want nvsentinel.dgxc.nvidia.com/v1", got)
	}
	if got := object.GetKind(); got != "MaintenanceRequest" {
		t.Fatalf("kind = %q, want MaintenanceRequest", got)
	}
	if got := object.GetName(); got != "planned-worker-01" {
		t.Fatalf("name = %q, want planned-worker-01", got)
	}

	spec, ok := object.Object["spec"].(map[string]any)
	if !ok {
		t.Fatalf("spec = %#v, want object", object.Object["spec"])
	}
	if got := spec["startTime"]; got != "2026-10-02T03:00:00Z" {
		t.Fatalf("startTime = %v, want 2026-10-02T03:00:00Z", got)
	}
	healthEvent, ok := spec["healthEvent"].(map[string]any)
	if !ok {
		t.Fatalf("healthEvent = %#v, want object", spec["healthEvent"])
	}
	if got := healthEvent["nodeName"]; got != "worker-01" {
		t.Fatalf("nodeName = %v, want worker-01", got)
	}
	if got := healthEvent["recommendedAction"]; got != "CUSTOM" {
		t.Fatalf("recommendedAction = %v, want CUSTOM", got)
	}
}

func TestMaintenanceRequestObjectRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name        string
		requestName string
		healthEvent map[string]any
		startTime   string
		wantError   string
	}{
		{
			name:        "missing request name",
			healthEvent: map[string]any{"nodeName": "worker-01"},
			startTime:   "2026-10-02T03:00:00Z",
			wantError:   "name is required",
		},
		{
			name:        "missing health event",
			requestName: "planned-worker-01",
			startTime:   "2026-10-02T03:00:00Z",
			wantError:   "health event is required",
		},
		{
			name:        "missing node name",
			requestName: "planned-worker-01",
			healthEvent: map[string]any{"checkName": "planned-maintenance"},
			startTime:   "2026-10-02T03:00:00Z",
			wantError:   "nodeName is required",
		},
		{
			name:        "invalid start time",
			requestName: "planned-worker-01",
			healthEvent: map[string]any{"nodeName": "worker-01"},
			startTime:   "tomorrow",
			wantError:   "invalid maintenance request start time",
		},
		{
			name:        "unknown health event field",
			requestName: "planned-worker-01",
			healthEvent: map[string]any{"nodeName": "worker-01", "unknown": true},
			startTime:   "2026-10-02T03:00:00Z",
			wantError:   "invalid maintenance request health event",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := maintenanceRequestObject(tt.requestName, tt.healthEvent, tt.startTime)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("maintenanceRequestObject() error = %v, want containing %q", err, tt.wantError)
			}
		})
	}
}

func TestMaintenanceRequestCreateDeleteLifecycle(t *testing.T) {
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	args := validMaintenanceRequestArgs()

	result, err := createMaintenanceRequestWithClient(t.Context(), client, args)
	if err != nil {
		t.Fatalf("createMaintenanceRequestWithClient() error = %v", err)
	}
	if result.Name != args.Name {
		t.Fatalf("created name = %q, want %q", result.Name, args.Name)
	}

	gvr := DefaultMaintenanceRequestGVR().GroupVersionResource
	created, err := client.Resource(gvr).Get(t.Context(), args.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get created MaintenanceRequest: %v", err)
	}
	spec, ok := created.Object["spec"].(map[string]any)
	if !ok || spec["startTime"] != args.StartTime {
		t.Fatalf("created spec = %#v, want startTime %q", created.Object["spec"], args.StartTime)
	}

	healthEvent, ok := spec["healthEvent"].(map[string]any)
	if !ok {
		t.Fatalf("created healthEvent = %#v, want object", spec["healthEvent"])
	}
	healthEvent["version"] = int64(1) // Kubernetes decodes JSON integer fields as int64.
	if _, err := client.Resource(gvr).Update(t.Context(), created, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update MaintenanceRequest with Kubernetes numeric representation: %v", err)
	}

	if _, err := createMaintenanceRequestWithClient(t.Context(), client, args); err != nil {
		t.Fatalf("idempotent create error = %v", err)
	}

	conflicting := args
	conflicting.HealthEvent = map[string]any{
		"nodeName":  "worker-01",
		"checkName": "different-maintenance",
	}
	if _, err := createMaintenanceRequestWithClient(t.Context(), client, conflicting); err == nil || !strings.Contains(err.Error(), "different spec") {
		t.Fatalf("conflicting create error = %v, want different spec", err)
	}

	if _, err := deleteMaintenanceRequestWithClient(t.Context(), client, deleteMaintenanceRequestArgs{Name: args.Name}); err != nil {
		t.Fatalf("deleteMaintenanceRequestWithClient() error = %v", err)
	}
	if _, err := client.Resource(gvr).Get(t.Context(), args.Name, metav1.GetOptions{}); !k8serrors.IsNotFound(err) {
		t.Fatalf("get after delete error = %v, want not found", err)
	}
	if _, err := deleteMaintenanceRequestWithClient(t.Context(), client, deleteMaintenanceRequestArgs{Name: args.Name}); err != nil {
		t.Fatalf("idempotent delete error = %v", err)
	}
}

func validMaintenanceRequestArgs() createMaintenanceRequestArgs {
	return createMaintenanceRequestArgs{
		ClusterName: "cluster-a",
		Name:        "planned-worker-01",
		HealthEvent: map[string]any{
			"version":                 1,
			"agent":                   "maestro",
			"componentClass":          "node",
			"checkName":               "planned-maintenance",
			"recommendedAction":       "CUSTOM",
			"customRecommendedAction": "external-remediation",
			"nodeName":                "worker-01",
		},
		StartTime: "2026-10-02T03:00:00Z",
	}
}
