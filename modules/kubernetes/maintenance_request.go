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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	nvsprotos "github.com/nvidia/nvsentinel/data-models/pkg/protos"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metaV1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
)

const (
	// CRD identity from maintenance_request.proto CRD annotation.
	defaultMaintenanceRequestGroup    = "nvsentinel.dgxc.nvidia.com"
	defaultMaintenanceRequestVersion  = "v1"
	defaultMaintenanceRequestResource = "maintenancerequests"
)

type (
	createMaintenanceRequestArgs struct {
		ClusterName string         `json:"cluster_name"`
		Name        string         `json:"name"`
		HealthEvent map[string]any `json:"health_event"`
		StartTime   string         `json:"start_time"`
	}
	createMaintenanceRequestResult struct {
		Name string `json:"name"`
		UID  string `json:"uid"`
	}
	deleteMaintenanceRequestArgs struct {
		ClusterName string `json:"cluster_name"`
		Name        string `json:"name"`
	}
	deleteMaintenanceRequestResult struct {
		Deleted bool `json:"deleted"`
	}
)

// DefaultMaintenanceRequestGVR returns the GVR for NVSentinel MaintenanceRequest CRs.
func DefaultMaintenanceRequestGVR() *GVR {
	return &GVR{
		GroupVersionResource: schema.GroupVersionResource{
			Group:    defaultMaintenanceRequestGroup,
			Version:  defaultMaintenanceRequestVersion,
			Resource: defaultMaintenanceRequestResource,
		},
	}
}

func maintenanceRequestObject(name string, healthEvent map[string]any, startTime string) (*unstructured.Unstructured, error) {
	if name == "" {
		return nil, fmt.Errorf("maintenance request name is required")
	}
	if len(healthEvent) == 0 {
		return nil, fmt.Errorf("maintenance request health event is required")
	}

	parsedStartTime, err := time.Parse(time.RFC3339, startTime)
	if err != nil {
		return nil, fmt.Errorf("invalid maintenance request start time %q: %w", startTime, err)
	}

	healthEventJSON, err := json.Marshal(healthEvent)
	if err != nil {
		return nil, fmt.Errorf("couldn't marshal maintenance request health event: %w", err)
	}

	var event nvsprotos.HealthEvent
	if unmarshalErr := protojson.Unmarshal(healthEventJSON, &event); unmarshalErr != nil {
		return nil, fmt.Errorf("invalid maintenance request health event: %w", unmarshalErr)
	}
	if event.GetNodeName() == "" {
		return nil, fmt.Errorf("maintenance request health event nodeName is required")
	}

	request := &nvsprotos.MaintenanceRequest{
		Spec: &nvsprotos.MaintenanceRequestSpec{
			HealthEvent: &event,
			StartTime:   timestamppb.New(parsedStartTime),
		},
	}
	requestJSON, err := protojson.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("couldn't marshal maintenance request: %w", err)
	}

	object := map[string]any{}
	if err := json.Unmarshal(requestJSON, &object); err != nil {
		return nil, fmt.Errorf("couldn't convert maintenance request to Kubernetes object: %w", err)
	}
	object["apiVersion"] = defaultMaintenanceRequestGroup + "/" + defaultMaintenanceRequestVersion
	object["kind"] = "MaintenanceRequest"
	object["metadata"] = map[string]any{"name": name}

	return &unstructured.Unstructured{Object: object}, nil
}

func (a *Activities) createMaintenanceRequest(ctx context.Context, args createMaintenanceRequestArgs) (*createMaintenanceRequestResult, error) {
	dynamicClient, err := a.DynamicClientForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get dynamic client: %w", err)
	}
	return createMaintenanceRequestWithClient(ctx, dynamicClient, args)
}

func maintenanceRequestSpecsEqual(left, right any) bool {
	leftJSON, err := json.Marshal(left)
	if err != nil {
		return false
	}
	rightJSON, err := json.Marshal(right)
	if err != nil {
		return false
	}

	return bytes.Equal(leftJSON, rightJSON)
}

func createMaintenanceRequestWithClient(ctx context.Context, dynamicClient dynamic.Interface, args createMaintenanceRequestArgs) (*createMaintenanceRequestResult, error) {
	request, err := maintenanceRequestObject(args.Name, args.HealthEvent, args.StartTime)
	if err != nil {
		return nil, err
	}
	requests := dynamicClient.Resource(DefaultMaintenanceRequestGVR().GroupVersionResource)
	created, err := requests.Create(ctx, request, metaV1.CreateOptions{})
	if k8serrors.IsAlreadyExists(err) {
		existing, getErr := requests.Get(ctx, args.Name, metaV1.GetOptions{})
		if getErr != nil {
			return nil, fmt.Errorf("couldn't get existing MaintenanceRequest %q: %w", args.Name, getErr)
		}
		if !maintenanceRequestSpecsEqual(existing.Object["spec"], request.Object["spec"]) {
			return nil, fmt.Errorf("MaintenanceRequest %q already exists with a different spec", args.Name)
		}
		created = existing
		err = nil
	}
	if err != nil {
		return nil, fmt.Errorf("couldn't create MaintenanceRequest %q: %w", args.Name, err)
	}

	return &createMaintenanceRequestResult{
		Name: created.GetName(),
		UID:  string(created.GetUID()),
	}, nil
}

func (a *Activities) deleteMaintenanceRequest(ctx context.Context, args deleteMaintenanceRequestArgs) (*deleteMaintenanceRequestResult, error) {
	if args.Name == "" {
		return nil, fmt.Errorf("maintenance request name is required")
	}

	dynamicClient, err := a.DynamicClientForContext(args.ClusterName)
	if err != nil {
		return nil, fmt.Errorf("couldn't get dynamic client: %w", err)
	}
	return deleteMaintenanceRequestWithClient(ctx, dynamicClient, args)
}

func deleteMaintenanceRequestWithClient(ctx context.Context, dynamicClient dynamic.Interface, args deleteMaintenanceRequestArgs) (*deleteMaintenanceRequestResult, error) {
	err := dynamicClient.Resource(DefaultMaintenanceRequestGVR().GroupVersionResource).Delete(ctx, args.Name, metaV1.DeleteOptions{})
	if err != nil && !k8serrors.IsNotFound(err) {
		return nil, fmt.Errorf("couldn't delete MaintenanceRequest %q: %w", args.Name, err)
	}

	return &deleteMaintenanceRequestResult{Deleted: true}, nil
}
