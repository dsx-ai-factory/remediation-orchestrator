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

	"github.com/oracle/oci-go-sdk/v65/objectstorage"
)

type objectStorageClient interface {
	CreatePreauthenticatedRequest(context.Context, objectstorage.CreatePreauthenticatedRequestRequest) (objectstorage.CreatePreauthenticatedRequestResponse, error)
}

func (a *ociObjectStorageActivities) objectStorageClient() (objectStorageClient, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.client != nil {
		return a.client, nil
	}

	ociConfig, err := a.config.RequiredOCIConfig()
	if err != nil {
		return nil, fmt.Errorf("create OCI configuration provider: %w", err)
	}

	client, err := objectstorage.NewObjectStorageClientWithConfigurationProvider(ociConfig)
	if err != nil {
		return nil, fmt.Errorf("create OCI object storage client: %w", err)
	}
	if a.endpointOverride != "" {
		client.Host = a.endpointOverride
	}
	a.client = client
	return client, nil
}
