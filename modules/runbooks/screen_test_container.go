// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"regexp"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
)

// ScreenTestContainerConfig names top-level secrets used by ScreenTest containers.
// It contains references only; values are resolved by the SSH activity.
type ScreenTestContainerConfig struct {
	RegistryUsernameSecret         string `toml:"registry_username_secret"`
	RegistryPasswordSecret         string `toml:"registry_password_secret"`
	OverrideEndpointSecret         string `toml:"override_endpoint_secret"`
	OverrideRegionSecret           string `toml:"override_region_secret"`
	OverrideBucketSecret           string `toml:"override_bucket_secret"`
	OverrideAccessIdentitySecret   string `toml:"override_access_identity_secret"`
	OverrideSecretCredentialSecret string `toml:"override_secret_credential_secret"`
}

var screenTestSecretName = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// Validate rejects incomplete mappings without exposing rejected values.
func (config *ScreenTestContainerConfig) Validate() error {
	if config == nil || !screenTestSecretName.MatchString(config.RegistryUsernameSecret) || !screenTestSecretName.MatchString(config.RegistryPasswordSecret) {
		return fmt.Errorf("screen_test_container requires valid registry secret reference names")
	}
	absent, valid := true, true
	for _, name := range []string{
		config.OverrideEndpointSecret, config.OverrideRegionSecret, config.OverrideBucketSecret,
		config.OverrideAccessIdentitySecret, config.OverrideSecretCredentialSecret,
	} {
		absent = absent && name == ""
		valid = valid && screenTestSecretName.MatchString(name)
	}
	if !absent && !valid {
		return fmt.Errorf("screen_test_container override secret references must be absent or five valid names")
	}
	return nil
}

type screenTestContainerSnapshot struct {
	Config *ScreenTestContainerConfig
}

type screenTestContainerConfigScopeKey struct{}

type screenTestContainerConfigScope struct {
	initialized bool
	config      ScreenTestContainerConfig
	err         error
}

func withNewScreenTestContainerConfigScope(ctx workflow.Context) workflow.Context {
	return workflow.WithValue(ctx, screenTestContainerConfigScopeKey{}, &screenTestContainerConfigScope{})
}

func withScreenTestContainerConfigScope(ctx workflow.Context) workflow.Context {
	if scope, _ := ctx.Value(screenTestContainerConfigScopeKey{}).(*screenTestContainerConfigScope); scope != nil {
		return ctx
	}
	return withNewScreenTestContainerConfigScope(ctx)
}

func (m *Module) getScreenTestContainerConfig(ctx workflow.Context) (ScreenTestContainerConfig, error) {
	scope, _ := ctx.Value(screenTestContainerConfigScopeKey{}).(*screenTestContainerConfigScope)
	if scope == nil {
		scope = &screenTestContainerConfigScope{}
	}
	if scope.initialized {
		return scope.config, scope.err
	}
	var snapshot screenTestContainerSnapshot
	err := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		// Validate before recording so malformed configuration never enters history.
		if m == nil || m.screenTestContainerConfig == nil {
			return screenTestContainerSnapshot{}
		}
		config := *m.screenTestContainerConfig
		if config.Validate() != nil {
			return screenTestContainerSnapshot{}
		}
		return screenTestContainerSnapshot{Config: &config}
	}).Get(&snapshot)
	// Replay skips the callback, so rebuild invocation state from the decoded marker.
	scope.initialized = true
	if err != nil {
		scope.err = fmt.Errorf("failed to decode screen_test_container snapshot")
	} else if err := snapshot.Config.Validate(); err != nil {
		scope.err = err
	} else {
		scope.config = *snapshot.Config
	}
	return scope.config, scope.err
}

type screenTestContainerExecutionConfig struct {
	secretEnvironment   map[string]enroot.SecretReference
	registryCredentials *enroot.RegistryCredentials
	overrideMode        string
}

func (config ScreenTestContainerConfig) executionConfig() screenTestContainerExecutionConfig {
	ref := func(name string) enroot.SecretReference {
		return enroot.SecretReference{Placeholder: "{secret:" + name + "}"}
	}
	execution := screenTestContainerExecutionConfig{
		registryCredentials: &enroot.RegistryCredentials{
			Username: ref(config.RegistryUsernameSecret),
			Password: ref(config.RegistryPasswordSecret),
		},
	}
	if config.OverrideEndpointSecret == "" {
		execution.overrideMode = "disabled"
	} else {
		execution.secretEnvironment = map[string]enroot.SecretReference{
			"SCREEN_TEST_OVERRIDE_ENDPOINT":          ref(config.OverrideEndpointSecret),
			"SCREEN_TEST_OVERRIDE_REGION":            ref(config.OverrideRegionSecret),
			"SCREEN_TEST_OVERRIDE_BUCKET":            ref(config.OverrideBucketSecret),
			"SCREEN_TEST_OVERRIDE_ACCESS_IDENTITY":   ref(config.OverrideAccessIdentitySecret),
			"SCREEN_TEST_OVERRIDE_SECRET_CREDENTIAL": ref(config.OverrideSecretCredentialSecret),
		}
	}
	return execution
}
