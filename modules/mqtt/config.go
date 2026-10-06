// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mqtt

import (
	"errors"
	"strings"
)

const (
	authMethodNone   = "none"
	authMethodOAuth2 = "oauth2"
)

// ModuleConfig holds TOML configuration for the MQTT module. Transport security
// and broker authentication are configured separately because in-cluster
// Event-Bus endpoints can use plaintext TCP with OAuth2.
type ModuleConfig struct {
	BrokerURL string `toml:"broker_url"`

	// MQTTClientID is the MQTT protocol client identifier.
	MQTTClientID string `toml:"mqtt_client_id"`

	// AuthMethod controls broker authentication. Supported values are "none"
	// and "oauth2". When unset, TLS broker URLs default to OAuth2 and plaintext
	// broker URLs default to none.
	AuthMethod string `toml:"auth_method"`

	SSATokenURL string `toml:"ssa_token_url"`
	ClientID    string `toml:"client_id"`
	Scope       string `toml:"scope"`

	// ClientSecretPath is read on each token mint so rotated secrets are picked
	// up without restarting Remediation Orchestrator.
	ClientSecretPath string `toml:"client_secret_path"`

	// RootCAPath is read when connecting so broker CA rotation can be picked up
	// by reconnecting.
	RootCAPath string `toml:"root_ca_path"`
}

func (c ModuleConfig) usesTLS() bool {
	return strings.HasPrefix(c.BrokerURL, "ssl://") || strings.HasPrefix(c.BrokerURL, "tls://")
}

func (c ModuleConfig) authMethod() string {
	if c.AuthMethod != "" {
		return strings.ToLower(c.AuthMethod)
	}
	if c.usesTLS() {
		return authMethodOAuth2
	}
	return authMethodNone
}

func (c ModuleConfig) usesOAuth2() bool {
	return c.authMethod() == authMethodOAuth2
}

func (c ModuleConfig) scope() string {
	if c.Scope == "" {
		return "mqtt"
	}
	return c.Scope
}

func (c ModuleConfig) Validate() error {
	if c.BrokerURL == "" {
		return errors.New("broker_url is required")
	}
	switch c.authMethod() {
	case authMethodNone, authMethodOAuth2:
	default:
		return errors.New("auth_method must be one of: none, oauth2")
	}
	if c.usesTLS() {
		if c.RootCAPath == "" {
			return errors.New("root_ca_path is required for TLS brokers")
		}
	}
	if c.usesOAuth2() {
		if c.SSATokenURL == "" {
			return errors.New("ssa_token_url is required for OAuth2 auth")
		}
		if c.ClientID == "" {
			return errors.New("client_id is required for OAuth2 auth")
		}
		if c.ClientSecretPath == "" {
			return errors.New("client_secret_path is required for OAuth2 auth")
		}
	}
	return nil
}
