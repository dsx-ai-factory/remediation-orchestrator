// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasm

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/ctreminiom/go-atlassian/v2/jira/sm"
	v3 "github.com/ctreminiom/go-atlassian/v2/jira/v3"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

type ModuleConfig struct {
	URL                 string                   `toml:"url" json:"url,omitempty" yaml:"url,omitempty"`
	ServiceDeskID       int                      `json:"service_desk_id,omitempty"  yaml:"service_desk_id,omitempty"  toml:"service_desk_id,omitempty"`
	RequestTypeID       int                      `json:"request_type_id,omitempty"  yaml:"request_type_id,omitempty"  toml:"request_type_id,omitempty"`
	Authentication      atlassian.Authentication `json:"authentication,omitempty" yaml:"authentication,omitempty" toml:"authentication,omitempty"`
	PollingInterval     atlassian.Duration       `json:"polling_interval,omitempty"  yaml:"polling_interval,omitempty"  toml:"polling_interval,omitempty"`
	DefaultCreateFields map[string]any           `json:"default_create_fields,omitempty"  yaml:"default_create_fields,omitempty"  toml:"default_create_fields,omitempty"`
}

// GetDefaultCreateFields returns the default create fields using workflow.SideEffect for determinism.
// This ensures that any modifications to DefaultCreateFields during workflow execution are captured
// and replayed correctly, avoiding non-deterministic errors.
func (cfg *ModuleConfig) GetDefaultCreateFields(ctx workflow.Context) (map[string]any, error) {
	var defaultCreateFields map[string]any
	encoded := workflow.SideEffect(ctx, func(ctx workflow.Context) interface{} {
		return cfg.DefaultCreateFields
	})
	err := encoded.Get(&defaultCreateFields)
	if err != nil {
		return nil, fmt.Errorf("failed to get default_create_fields from SideEffect: %w", err)
	}
	return defaultCreateFields, nil
}

func (cfg ModuleConfig) Validate() error {
	if err := cfg.Authentication.Validate(); err != nil {
		return err
	}
	if cfg.ServiceDeskID == 0 {
		return errors.New("a service desk ID must be specified")
	}
	if cfg.RequestTypeID == 0 {
		return errors.New("a request type ID must be specified")
	}
	if cfg.URL == "" {
		return errors.New("the Jira server URL must be specified")
	}
	return nil
}

func (cfg ModuleConfig) JiraClients() (*sm.Client, *v3.Client, error) {
	// Create the Jira SM client
	client, err := sm.New(&http.Client{Transport: otelhttp.NewTransport(nil)}, cfg.URL)
	if err != nil {
		return nil, nil, fmt.Errorf("could not create Jira client: %w", err)
	}
	// and authenticate
	if err = cfg.Authentication.Configure(client.Auth); err != nil {
		return nil, nil, fmt.Errorf("could not configure Jira SM client authentication: %w", err)
	}

	// Make a jira Software client for the same server, with the same auth.
	// we use this for calls that don't exist in the servicedesk api or are
	// deficient.
	swClient, err := v3.New(client.HTTP, client.Site.String())
	if err != nil {
		return nil, nil, fmt.Errorf("could not create Jira SW client: %w", err)
	}
	swClient.Auth = client.Auth

	return client, swClient, nil
}
