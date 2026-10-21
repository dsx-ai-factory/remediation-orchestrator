// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"strings"
)

// FixtureConfig keeps test-only proxies and Kubernetes disruption scoped to a
// dedicated deployment; it never discovers or selects production resources.
type FixtureConfig struct {
	ClientCertificateSHA256 []string          `toml:"client_certificate_sha256"`
	RESTPublicURL           string            `toml:"rest_public_url"`
	GRPCPublicAddress       string            `toml:"grpc_public_address"`
	MQTTPublicURL           string            `toml:"mqtt_public_url"`
	RESTTLS                 TLS               `toml:"rest_tls"`
	DeploymentUID           string            `toml:"deployment_uid"`
	ConfigMapUID            string            `toml:"config_map_uid"`
	ConfigKey               string            `toml:"config_key"`
	MQTTModule              string            `toml:"mqtt_module"`
	StateFile               string            `toml:"state_file"`
	RetainedBaselines       map[string]string `toml:"retained_baselines"`
	DataHall                string            `toml:"data_hall"`
	Org                     string            `toml:"org"`
	RESTUpstream            string            `toml:"rest_upstream"`
	RESTTokenEnv            string            `toml:"rest_token_env"`
	GRPCUpstream            string            `toml:"grpc_upstream"`
	GRPCTLS                 TLS               `toml:"grpc_tls"`
	ServerTLS               TLS               `toml:"server_tls"`
	ClientCA                string            `toml:"client_ca"`
	RESTListen              string            `toml:"rest_listen"`
	GRPCListen              string            `toml:"grpc_listen"`
	MQTTListen              string            `toml:"mqtt_listen"`
	ControlListen           string            `toml:"control_listen"`
	ControlURL              string            `toml:"control_url"`
	ControlTLS              TLS               `toml:"control_tls"`
	ControlTokenEnv         string            `toml:"control_token_env"`
	KubeContext             string            `toml:"kube_context"`
	Namespace               string            `toml:"namespace"`
	Deployment              string            `toml:"deployment"`
	ConfigMap               string            `toml:"config_map"`
	Container               string            `toml:"container"`
	FailureState            string            `toml:"failure_state"`
	FailureCauses           map[string]string `toml:"failure_causes"`
}

func (c FixtureConfig) validate() error {
	if c.Org == "." || c.Org == ".." || strings.ContainsAny(c.Org, "/?#") {
		return fmt.Errorf("fixture org must be one path segment")
	}
	for _, value := range []string{c.RESTPublicURL, c.GRPCPublicAddress, c.MQTTPublicURL, c.DeploymentUID, c.ConfigMapUID, c.ConfigKey, c.MQTTModule, c.StateFile, c.DataHall, c.Org, c.RESTUpstream, c.RESTTokenEnv, c.GRPCUpstream, c.RESTListen, c.GRPCListen, c.MQTTListen, c.ControlListen, c.ControlURL, c.ControlTokenEnv, c.KubeContext, c.Namespace, c.Deployment, c.ConfigMap, c.Container, c.FailureState} {
		if value == "" || strings.HasPrefix(value, "-") {
			return fmt.Errorf("fixture requires explicit upstreams, TLS listeners, Kubernetes scope and failure contract")
		}
	}
	if c.ServerTLS.Certificate == "" || c.ServerTLS.Key == "" || c.ClientCA == "" || c.GRPCTLS.Certificate == "" || c.GRPCTLS.Key == "" {
		return fmt.Errorf("fixture requires server certificates, trusted client CA and upstream admin mTLS credentials")
	}
	for _, address := range []string{c.RESTUpstream, c.RESTPublicURL, c.ControlURL} {
		u, err := url.Parse(address)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return fmt.Errorf("fixture HTTP addresses must use HTTPS without embedded credentials or queries")
		}
	}
	for _, address := range []string{c.RESTListen, c.GRPCListen, c.MQTTListen, c.ControlListen, c.GRPCPublicAddress, c.GRPCUpstream} {
		if _, _, err := net.SplitHostPort(address); err != nil {
			return fmt.Errorf("fixture listeners and gRPC addresses require host:port")
		}
	}
	u, err := url.Parse(c.MQTTPublicURL)
	if err != nil || (u.Scheme != "ssl" && u.Scheme != "tls") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("fixture MQTT public URL must use TLS without embedded credentials")
	}
	if _, _, err = net.SplitHostPort(u.Host); err != nil {
		return fmt.Errorf("fixture MQTT public URL requires an explicit port")
	}
	if len(c.ClientCertificateSHA256) == 0 {
		return fmt.Errorf("fixture requires pinned leaf certificate fingerprints for approved test clients")
	}
	for _, fingerprint := range c.ClientCertificateSHA256 {
		raw, decodeErr := hex.DecodeString(fingerprint)
		if decodeErr != nil || len(raw) != 32 {
			return fmt.Errorf("fixture client certificate fingerprints must be SHA256 hex")
		}
	}
	if !filepath.IsAbs(c.StateFile) || len(c.RetainedBaselines) == 0 {
		return fmt.Errorf("private state file and explicit retained topic baselines are required")
	}
	for _, action := range []string{"restart", "firmware"} {
		if !json.Valid([]byte(c.FailureCauses[action])) {
			return fmt.Errorf("fixture requires approved JSON failure causes for both actions")
		}
	}
	return nil
}
