// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package launchlayer

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/ssaauth"
)

// ModuleConfig binds one workflow module to one LaunchLayer organization.
// Credentials are shared with other SSA clients, but tokens are scope-specific.
type ModuleConfig struct {
	VPCURL           string `toml:"vpc_url" json:"vpc_url"`
	ComputeURL       string `toml:"compute_url" json:"compute_url"`
	OrgID            string `toml:"org_id" json:"org_id"`
	UserID           string `toml:"user_id" json:"user_id"`
	Username         string `toml:"username" json:"username"`
	SSATokenURL      string `toml:"ssa_token_url" json:"ssa_token_url"`
	ClientID         string `toml:"client_id" json:"client_id"`
	ClientSecretPath string `toml:"client_secret_path" json:"client_secret_path"`
	Scope            string `toml:"scope" json:"scope"`
	RequestTimeout   string `toml:"request_timeout" json:"request_timeout"`
}

// Validate rejects ambiguous endpoints before any credential is read.
func (c ModuleConfig) Validate() error {
	for name, raw := range map[string]string{"vpc_url": c.VPCURL, "compute_url": c.ComputeURL, "ssa_token_url": c.SSATokenURL} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("%s must be an HTTPS URL without credentials, query, or fragment", name)
		}
	}
	if strings.TrimSpace(c.OrgID) == "" {
		return errors.New("org_id is required")
	}
	if _, err := c.timeout(); err != nil {
		return err
	}
	return c.ssaConfig().Validate()
}

func (c ModuleConfig) timeout() (time.Duration, error) {
	if c.RequestTimeout == "" {
		return 30 * time.Second, nil
	}
	d, err := time.ParseDuration(c.RequestTimeout)
	if err != nil || d <= 0 || d > 5*time.Minute {
		return 0, errors.New("request_timeout must be positive and at most 5m")
	}
	return d, nil
}

func (c ModuleConfig) ssaConfig() ssaauth.Config {
	return ssaauth.Config{TokenURL: c.SSATokenURL, ClientID: c.ClientID, ClientSecretPath: c.ClientSecretPath, Scope: c.Scope}
}
