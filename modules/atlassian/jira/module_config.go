// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	v2 "github.com/ctreminiom/go-atlassian/v2/jira/v2"
	v3 "github.com/ctreminiom/go-atlassian/v2/jira/v3"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

type ModuleConfig struct {
	Connections            map[string]*ConnectionConfig `toml:"connections" json:"connections,omitempty"`
	CaseJQLPollingInterval time.Duration                `toml:"case_jql_polling_interval" json:"case_jql_polling_interval,omitempty"`
}

func (cfg ModuleConfig) Validate() error {
	for name, ccfg := range cfg.Connections {
		if err := ccfg.Validate(); err != nil {
			return fmt.Errorf("failed to validate %q: %w", name, err)
		}
	}
	return nil
}

type ConnectionConfig struct {
	URL            string                   `toml:"url" json:"url,omitempty" yaml:"url,omitempty"`
	Authentication atlassian.Authentication `json:"authentication,omitempty" yaml:"authentication,omitempty" toml:"authentication,omitempty"`

	// Cached after version detection (not serialized).
	// Runtime module paths call this through jiraClientProvider, which serializes
	// first-use client creation per connection.
	detectedVersion int `toml:"-" json:"-"`
}

func (cfg ConnectionConfig) Validate() error {
	if cfg.URL == "" {
		return nil
	}
	if err := cfg.Authentication.Validate(); err != nil {
		return err
	}
	return nil
}

// Shared HTTP client pool for connection reuse
var (
	httpClientPool sync.Map // key: baseURL, value: *http.Client
)

// getSharedHTTPClient returns a shared HTTP client for the given base URL.
// Clients are cached to enable connection pooling across activity invocations.
func getSharedHTTPClient(baseURL string) *http.Client {
	if cached, ok := httpClientPool.Load(baseURL); ok {
		return cached.(*http.Client)
	}

	client := &http.Client{
		Transport: otelhttp.NewTransport(&http.Transport{
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 10,
			IdleConnTimeout:     90 * time.Second,
			DisableKeepAlives:   false,
		}),
		Timeout: 30 * time.Second,
	}

	httpClientPool.Store(baseURL, client)
	return client
}

// GetAPIVersion detects and caches the API version (2 or 3) for this connection.
// The detection happens on first runtime client creation by calling the server info endpoint.
// This method returns the cached version after detection.
//
// On failure, returns an error without fallback; activities can be retried by Temporal.
func (cfg *ConnectionConfig) GetAPIVersion(ctx context.Context) (int, error) {
	// Return cached version if already detected
	if cfg.detectedVersion != 0 {
		return cfg.detectedVersion, nil
	}

	// Detect version by calling server info with v2 client
	v2Client, err := v2.New(getSharedHTTPClient(cfg.URL), cfg.URL)
	if err != nil {
		return 0, fmt.Errorf("failed to create Jira V2 client for %s: %w", cfg.URL, err)
	}

	if err = cfg.Authentication.Configure(v2Client.Auth); err != nil {
		return 0, fmt.Errorf("failed to configure authentication for %s: %w", cfg.URL, err)
	}
	v2Client.Auth.SetExperimentalFlag()

	serverInfo, err := atlassian.ErrorFromResponseWithValue(v2Client.Server.Info(ctx))
	if err != nil {
		return 0, fmt.Errorf("failed to get server information from %s: %w", cfg.URL, err)
	}

	// Validate that we got a meaningful response
	if serverInfo == nil {
		return 0, fmt.Errorf("received nil server info response from %s", cfg.URL)
	}

	// Determine API version based on deployment type
	// Jira Server uses v2 API, Jira Cloud uses v3 API
	if strings.EqualFold(serverInfo.DeploymentType, "Server") {
		cfg.detectedVersion = 2
	} else if serverInfo.DeploymentType == "" {
		// Empty deployment type is unexpected - fail clearly
		return 0, fmt.Errorf("server info from %s has empty DeploymentType field", cfg.URL)
	} else {
		// Cloud or any other deployment type defaults to v3
		cfg.detectedVersion = 3
	}

	return cfg.detectedVersion, nil
}

// CreateClient creates a new client instance for use in activities.
// The client will be either v2 or v3 based on the detected API version.
func (cfg *ConnectionConfig) CreateClient(ctx context.Context) (*connectionImpl, error) {
	apiVersion, err := cfg.GetAPIVersion(ctx)
	if err != nil {
		return nil, err
	}

	httpClient := getSharedHTTPClient(cfg.URL)

	if apiVersion == 2 {
		v2Client, err2 := v2.New(httpClient, cfg.URL)
		if err2 != nil {
			return nil, fmt.Errorf("could not create Jira V2 client: %w", err2)
		}
		if err = cfg.Authentication.Configure(v2Client.Auth); err != nil {
			return nil, fmt.Errorf("could not configure authentication: %w", err)
		}
		v2Client.Auth.SetExperimentalFlag()

		return &connectionImpl{
			connector: v2Client,
			isV3:      false,
		}, nil
	}

	v3Client, err3 := v3.New(httpClient, cfg.URL)
	if err3 != nil {
		return nil, fmt.Errorf("could not create Jira V3 client: %w", err3)
	}
	if err = cfg.Authentication.Configure(v3Client.Auth); err != nil {
		return nil, fmt.Errorf("could not configure authentication: %w", err)
	}
	v3Client.Auth.SetExperimentalFlag()

	return &connectionImpl{
		connector: v3Client,
		isV3:      true,
	}, nil
}
