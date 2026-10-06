// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ociobjectstorage

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/objectstorage"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/oci"
)

const (
	errorTypeInvalidAccessType = "InvalidAccessType"
	errorTypeInvalidOCIConfig  = "InvalidOCIConfig"
)

type ociObjectStorageActivities struct {
	mu               sync.Mutex
	client           objectStorageClient
	config           oci.BaseModuleConfig
	namespace        string
	endpointOverride string
}

func newOCIObjectStorageActivity(config oci.BaseModuleConfig, namespace, endpointOverride string) *ociObjectStorageActivities {
	return &ociObjectStorageActivities{
		config:           config,
		namespace:        namespace,
		endpointOverride: endpointOverride,
	}
}

type (
	createPreauthenticatedRequestURLArgs struct {
		Name         string
		BucketName   string
		ObjectPrefix string
		AccessType   string
	}

	createPreauthenticatedRequestURLResult struct {
		PreauthenticatedRequestURL string
	}
)

func (a *ociObjectStorageActivities) createPreauthenticatedRequestURL(ctx context.Context, args createPreauthenticatedRequestURLArgs) (*createPreauthenticatedRequestURLResult, error) {
	l := activity.GetLogger(ctx)
	l = log.With(l, "ObjectPrefix", args.ObjectPrefix, "AccessType", args.AccessType)

	accessType, ok := objectstorage.GetMappingCreatePreauthenticatedRequestDetailsAccessTypeEnum(args.AccessType)
	if !ok {
		l.Error("Invalid value specified for access type", "access_type", args.AccessType)
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("invalid value specified for access type: %s", args.AccessType),
			errorTypeInvalidAccessType,
			nil,
		)
	}

	details := objectstorage.CreatePreauthenticatedRequestDetails{
		Name:        &args.Name,
		AccessType:  accessType,
		ObjectName:  &args.ObjectPrefix,
		TimeExpires: &common.SDKTime{Time: time.Now().Add(30 * 24 * time.Hour)},
	}

	req := objectstorage.CreatePreauthenticatedRequestRequest{
		CreatePreauthenticatedRequestDetails: details,
		NamespaceName:                        &a.namespace,
		BucketName:                           &args.BucketName,
	}

	// by default, allow listing objects if access type is any object read or any object read write
	if accessType == objectstorage.CreatePreauthenticatedRequestDetailsAccessTypeAnyobjectread || accessType == objectstorage.CreatePreauthenticatedRequestDetailsAccessTypeAnyobjectreadwrite {
		req.BucketListingAction = objectstorage.PreauthenticatedRequestBucketListingActionListobjects
	}

	l.Info("Creating preauthenticated request", "request", req)
	client, err := a.objectStorageClient()
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("initialize OCI object storage client: %v", err),
			errorTypeInvalidOCIConfig,
			err,
		)
	}

	resp, err := client.CreatePreauthenticatedRequest(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("failed to create preauthenticated request: %w", err)
	}

	if resp.FullPath == nil {
		return nil, fmt.Errorf("failed to create preauthenticated request: full path is nil")
	}

	return &createPreauthenticatedRequestURLResult{
		PreauthenticatedRequestURL: *resp.FullPath,
	}, nil
}
