// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package gcp

import (
	"context"
	"errors"
	"fmt"
	"sync"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/logging/logadmin"
	"google.golang.org/api/option"
)

type gcpClientFactory func(context.Context, *ModuleConfig) (*gcpClients, error)

type gcpClients struct {
	instancesClient            *compute.InstancesClient
	zoneOperationsClient       *compute.ZoneOperationsClient
	reservationsClient         *compute.ReservationsClient
	reservationBlocksClient    *compute.ReservationBlocksClient
	reservationSubBlocksClient *compute.ReservationSubBlocksClient
	// loggingClient reads Cloud Logging audit entries. It is nil when an
	// endpoint override is configured (tests/sim), since the logging API has
	// no simulator and is only exercised by the repair-event check.
	loggingClient *logadmin.Client
}

func (clients *gcpClients) Close() error {
	if clients == nil {
		return nil
	}

	var errs []error
	if clients.instancesClient != nil {
		errs = append(errs, clients.instancesClient.Close())
	}
	if clients.zoneOperationsClient != nil {
		errs = append(errs, clients.zoneOperationsClient.Close())
	}
	if clients.reservationsClient != nil {
		errs = append(errs, clients.reservationsClient.Close())
	}
	if clients.reservationBlocksClient != nil {
		errs = append(errs, clients.reservationBlocksClient.Close())
	}
	if clients.reservationSubBlocksClient != nil {
		errs = append(errs, clients.reservationSubBlocksClient.Close())
	}
	if clients.loggingClient != nil {
		errs = append(errs, clients.loggingClient.Close())
	}
	return errors.Join(errs...)
}

type lazyGCPClientProvider struct {
	config  ModuleConfig
	factory gcpClientFactory

	mu      sync.Mutex
	clients *gcpClients
}

func newLazyGCPClientProvider(config *ModuleConfig) *lazyGCPClientProvider {
	configCopy := *config
	return &lazyGCPClientProvider{
		config:  configCopy,
		factory: newGCPClients,
	}
}

func (p *lazyGCPClientProvider) Clients(ctx context.Context) (*gcpClients, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.clients != nil {
		return p.clients, nil
	}

	clients, err := p.factory(ctx, &p.config)
	if err != nil {
		return nil, fmt.Errorf("creating GCP clients: %w", err)
	}
	p.clients = clients
	return clients, nil
}

func newGCPClients(ctx context.Context, config *ModuleConfig) (*gcpClients, error) {
	opts := []option.ClientOption{}
	if config.Endpoint != "" {
		opts = append(opts,
			option.WithEndpoint(config.Endpoint),
			option.WithoutAuthentication(),
		)
	}

	clients := &gcpClients{}
	success := false
	defer func() {
		if !success {
			_ = clients.Close()
		}
	}()

	var err error
	clients.instancesClient, err = compute.NewInstancesRESTClient(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create instances client: %w", err)
	}
	clients.zoneOperationsClient, err = compute.NewZoneOperationsRESTClient(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create zone operations client: %w", err)
	}
	clients.reservationsClient, err = compute.NewReservationsRESTClient(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create reservations client: %w", err)
	}
	clients.reservationBlocksClient, err = compute.NewReservationBlocksRESTClient(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create reservation blocks client: %w", err)
	}
	clients.reservationSubBlocksClient, err = compute.NewReservationSubBlocksRESTClient(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create reservation sub blocks client: %w", err)
	}

	// The endpoint override is a compute REST simulator with no logging API, so
	// skip the logging client there; the repair-event check is not simulated.
	if config.Endpoint == "" {
		clients.loggingClient, err = logadmin.NewClient(ctx, "projects/"+config.Project)
		if err != nil {
			return nil, fmt.Errorf("failed to create logging client: %w", err)
		}
	}

	success = true
	return clients, nil
}
