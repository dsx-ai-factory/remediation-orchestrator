// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
