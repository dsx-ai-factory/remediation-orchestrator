// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jsmassets

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/ctreminiom/go-atlassian/v2/assets"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

type ModuleConfig struct {
	URL            string                   `toml:"url" json:"url,omitempty" yaml:"url,omitempty"`
	WorkspaceID    string                   `json:"workspace_id,omitempty"  yaml:"workspace_id,omitempty"  toml:"workspace_id,omitempty"`
	Authentication atlassian.Authentication `json:"authentication,omitempty" yaml:"authentication,omitempty" toml:"authentication,omitempty"`
}

func (cfg ModuleConfig) Validate() error {
	if err := cfg.Authentication.Validate(); err != nil {
		return err
	}
	if cfg.WorkspaceID == "" {
		return errors.New("a workspace ID must be specified")
	}
	if cfg.URL == "" {
		return errors.New("the Jira server URL must be specified")
	}
	return nil
}

func (cfg ModuleConfig) JiraAssetsClient() (*assets.Client, error) {
	client, err := assets.New(&http.Client{Transport: otelhttp.NewTransport(nil)}, cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("could not create Jira assets client: %w", err)
	}
	// and authenticate
	if err = cfg.Authentication.Configure(client.Auth); err != nil {
		return nil, fmt.Errorf("could not configure Jira SM Assets authentication: %w", err)
	}

	return client, nil
}
