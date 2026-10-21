// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestModuleConfigDefaultsAndValidation(t *testing.T) {
	t.Parallel()
	config := ModuleConfig{
		GRPCEndpoint: "https://example.test",
		ClientID:     "client",
		ClientSecret: "secret",
	}.WithDefaults()
	if config.DefaultProject != defaultProject {
		t.Fatalf("DefaultProject = %q, want %q", config.DefaultProject, defaultProject)
	}
	if config.requestTimeout() != 30*time.Second || config.operationWaitTimeout() != 10*time.Minute {
		t.Fatalf("unexpected timeout defaults: request=%s operation=%s", config.requestTimeout(), config.operationWaitTimeout())
	}
	if config.RetryCount != 5 {
		t.Fatalf("RetryCount = %d, want 5", config.RetryCount)
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestModuleConfigRejectsUnsafeEndpointsAndNegativeRetries(t *testing.T) {
	t.Parallel()
	tests := []ModuleConfig{
		{GRPCEndpoint: "http://example.test", ClientID: "client", ClientSecret: "secret"},
		{ClientID: "client", ClientSecret: "secret"},
		{GRPCEndpoint: "https://example.test", RetryCount: -1, ClientID: "client", ClientSecret: "secret"},
		{GRPCEndpoint: "https://example.test", RequestTimeout: "1m", ClientID: "client", ClientSecret: "secret"},
	}
	for _, config := range tests {
		if err := config.Validate(); err == nil {
			t.Fatalf("Validate() unexpectedly accepted %+v", config)
		}
	}
}

func TestModuleConfigAllowsExactExternalEndpointPlaceholders(t *testing.T) {
	t.Parallel()
	placeholders := []string{
		"{env:FIREBIRD_GRPC_ENDPOINT}",
		"{file:/run/secrets/firebird-endpoint}",
		"{jsonfile:/run/secrets/firebird.json:grpc_endpoint}",
		"{jsonfile_as_file:/run/secrets/firebird.json:grpc_endpoint}",
	}
	for _, placeholder := range placeholders {
		config := ModuleConfig{
			GRPCEndpoint: placeholder,
			ClientID:     "client",
			ClientSecret: "secret",
		}
		if err := config.Validate(); err != nil {
			t.Errorf("Validate() rejected grpc_endpoint %q: %v", placeholder, err)
		}
	}
}

func TestModuleConfigRejectsMalformedOrEmbeddedEndpointPlaceholders(t *testing.T) {
	t.Parallel()
	endpoints := []string{
		"https://{env:FIREBIRD_GRPC_ENDPOINT}",
		"{env:firebird_grpc_endpoint}",
		"{env:FIREBIRD_GRPC_ENDPOINT}/suffix",
		"{jsonfile:/run/secrets/firebird.json}",
		"{unsupported:FIREBIRD_GRPC_ENDPOINT}",
	}
	for _, endpoint := range endpoints {
		config := ModuleConfig{
			GRPCEndpoint: endpoint,
			ClientID:     "client",
			ClientSecret: "secret",
		}
		if err := config.Validate(); err == nil {
			t.Errorf("Validate() accepted grpc_endpoint %q", endpoint)
		}
	}
}

func TestModuleConfigErrorsDoNotExposeSecret(t *testing.T) {
	t.Parallel()
	const secret = "do-not-print-this"
	config := ModuleConfig{
		GRPCEndpoint: "not-an-endpoint",
		ClientID:     "client",
		ClientSecret: secret,
	}
	err := config.Validate()
	if err == nil {
		t.Fatal("Validate() unexpectedly succeeded")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("validation error exposed client secret: %v", err)
	}
}

func TestWorkflowConfigValuesAreRecordedAsSideEffects(t *testing.T) {
	t.Parallel()
	config := ModuleConfig{
		OperationWaitTimeout: "2m",
		HostnameTag:          "canonical-hostname",
		KnowledgeGraphTags:   []string{"role"},
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		timeout, err := config.operationWaitTimeoutForWorkflow(ctx)
		if err != nil {
			return err
		}
		if timeout != 2*time.Minute {
			return fmt.Errorf("operation timeout = %s, want 2m", timeout)
		}
		hostnameTag, err := config.hostnameTagForWorkflow(ctx)
		if err != nil {
			return err
		}
		if hostnameTag != "canonical-hostname" {
			return fmt.Errorf("hostname tag = %q", hostnameTag)
		}
		knowledgeGraphConfig, err := config.knowledgeGraphConfigForWorkflow(ctx)
		if err != nil {
			return err
		}
		if knowledgeGraphConfig.HostnameTag != "canonical-hostname" ||
			len(knowledgeGraphConfig.Tags) != 1 ||
			knowledgeGraphConfig.Tags[0] != "role" {
			return fmt.Errorf("knowledge graph config = %+v", knowledgeGraphConfig)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
}
